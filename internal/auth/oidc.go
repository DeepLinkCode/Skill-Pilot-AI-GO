package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// FlowTTL bounds how long a user may take on the Universal Login page.
const FlowTTL = 10 * time.Minute

// OIDCConfig configures the OpenID Connect relying party.
type OIDCConfig struct {
	Issuer       string // e.g. https://tenant.us.auth0.com/
	ClientID     string
	ClientSecret string
	Scopes       []string
	HTTPClient   *http.Client // optional; used for discovery, JWKS and the token exchange
}

// OIDC is an Authorization Code + PKCE relying party. Discovery is lazy and retried,
// so a temporary identity-provider outage does not stop the server from starting.
type OIDC struct {
	cfg      OIDCConfig
	mu       sync.Mutex
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
}

// NewOIDC creates a relying party; nothing is fetched until first use.
func NewOIDC(cfg OIDCConfig) *OIDC {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &OIDC{cfg: cfg}
}

func (o *OIDC) ctx(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, o.cfg.HTTPClient)
}

func (o *OIDC) init(ctx context.Context) (*oidc.Provider, *oidc.IDTokenVerifier, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil {
		return o.provider, o.verifier, nil
	}
	// Discovery is shared by all later requests, so it must not inherit one request's cancellation.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(o.ctx(dctx), o.cfg.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("oidc discovery: %w", err)
	}
	o.provider = p
	o.verifier = p.VerifierContext(o.ctx(context.Background()), &oidc.Config{ClientID: o.cfg.ClientID})
	return o.provider, o.verifier, nil
}

func (o *OIDC) oauth(p *oidc.Provider, redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		Endpoint:     p.Endpoint(),
		RedirectURL:  redirectURI,
		Scopes:       o.cfg.Scopes,
	}
}

// AuthCodeURL starts a login: it returns the provider URL to redirect to and the flow to persist.
func (o *OIDC) AuthCodeURL(ctx context.Context, redirectURI, returnTo string, extra url.Values) (string, Flow, error) {
	p, _, err := o.init(ctx)
	if err != nil {
		return "", Flow{}, err
	}
	state, err := NewToken()
	if err != nil {
		return "", Flow{}, err
	}
	nonce, err := NewToken()
	if err != nil {
		return "", Flow{}, err
	}
	f := Flow{State: state, Nonce: nonce, Verifier: oauth2.GenerateVerifier(), RedirectURI: redirectURI, ReturnTo: returnTo}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(f.Verifier)}
	for k, v := range extra {
		if len(v) > 0 {
			opts = append(opts, oauth2.SetAuthURLParam(k, v[0]))
		}
	}
	return o.oauth(p, redirectURI).AuthCodeURL(state, opts...), f, nil
}

// ErrInvalidToken means the provider returned a token that failed verification.
var ErrInvalidToken = errors.New("auth: id token failed verification")

// Exchange redeems the authorization code and verifies the ID token (signature, issuer,
// audience, expiry and nonce). Only the verified identity is returned; tokens are discarded.
func (o *OIDC) Exchange(ctx context.Context, f Flow, code string) (Identity, error) {
	p, verifier, err := o.init(ctx)
	if err != nil {
		return Identity{}, err
	}
	tok, err := o.oauth(p, f.RedirectURI).Exchange(o.ctx(ctx), code, oauth2.VerifierOption(f.Verifier))
	if err != nil {
		return Identity{}, fmt.Errorf("token exchange: %w", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return Identity{}, fmt.Errorf("%w: no id_token in token response", ErrInvalidToken)
	}
	idt, err := verifier.Verify(o.ctx(ctx), raw)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if idt.Nonce != f.Nonce {
		return Identity{}, fmt.Errorf("%w: nonce mismatch", ErrInvalidToken)
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
		Nickname      string `json:"nickname"`
		Picture       string `json:"picture"`
	}
	if err := idt.Claims(&claims); err != nil {
		return Identity{}, fmt.Errorf("%w: claims: %v", ErrInvalidToken, err)
	}
	id := Identity{Issuer: idt.Issuer, Subject: idt.Subject, Email: claims.Email, EmailVerified: claims.EmailVerified,
		Name: strings.TrimSpace(claims.Name), Picture: strings.TrimSpace(claims.Picture)}
	if id.Name == "" || id.Name == claims.Email {
		id.Name = cmpOr(strings.TrimSpace(claims.Nickname), id.Name)
	}
	if err := id.Normalize(); err != nil {
		return Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	return id, nil
}

// LogoutURL returns the Auth0 logout endpoint that clears the provider session and
// returns the browser to returnTo (which must be listed in Auth0's Allowed Logout URLs).
func (o *OIDC) LogoutURL(returnTo string) string {
	u, err := url.Parse(o.cfg.Issuer)
	if err != nil {
		return returnTo
	}
	u = u.JoinPath("v2", "logout")
	u.RawQuery = url.Values{"client_id": {o.cfg.ClientID}, "returnTo": {returnTo}}.Encode()
	return u.String()
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
