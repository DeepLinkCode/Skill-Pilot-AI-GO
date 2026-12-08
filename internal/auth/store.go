// Package auth implements sign-in: OIDC (Auth0) login flows, the mapping from a stable
// external identity (issuer + subject) to a SkillPilot profile, and server-side sessions.
//
// Secrets never leave the server: the browser holds only a random session token, the
// database stores only a keyed hash of it, and ID/access tokens are discarded after
// the callback has verified them.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
)

// ErrNoSession means the token is unknown, expired or revoked.
var ErrNoSession = errors.New("auth: no valid session")

// renewAfter limits how often a session's sliding idle expiry is written back.
const renewAfter = 5 * time.Minute

// Store persists identities, sessions and pending login flows.
type Store struct {
	pool *pgxpool.Pool
	key  []byte
}

// NewStore creates a Store. key (SESSION_SECRET) keys the token hashes, so a database
// dump alone cannot be turned into a usable session cookie.
func NewStore(pool *pgxpool.Pool, key []byte) *Store {
	return &Store{pool: pool, key: key}
}

// NewToken returns a random URL-safe token with 256 bits of entropy.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Store) hash(token string) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(token))
	return mac.Sum(nil)
}

// Session is a verified server-side session.
type Session struct {
	UserID        int64
	IdleExpiresAt time.Time
	ExpiresAt     time.Time
}

// CreateSession starts a session for userID and returns the cookie token.
func (s *Store) CreateSession(ctx context.Context, userID int64, idle, maxLife time.Duration) (string, Session, error) {
	token, err := NewToken()
	if err != nil {
		return "", Session{}, err
	}
	sess := Session{UserID: userID}
	err = s.pool.QueryRow(ctx, `INSERT INTO auth_sessions (token_hash, user_id, idle_expires_at, expires_at)
		VALUES ($1, $2, now() + make_interval(secs => $3), now() + make_interval(secs => $4))
		RETURNING idle_expires_at, expires_at`,
		s.hash(token), userID, idle.Seconds(), max(idle, maxLife).Seconds()).Scan(&sess.IdleExpiresAt, &sess.ExpiresAt)
	if err != nil {
		return "", Session{}, err
	}
	return token, sess, nil
}

// Session verifies token and slides its idle expiry forward (never past the absolute expiry).
func (s *Store) Session(ctx context.Context, token string, idle time.Duration) (Session, error) {
	if token == "" || len(token) > 128 {
		return Session{}, ErrNoSession
	}
	h := s.hash(token)
	var sess Session
	var lastSeen, now time.Time
	err := s.pool.QueryRow(ctx, `SELECT user_id, last_seen_at, idle_expires_at, expires_at, now() FROM auth_sessions
		WHERE token_hash = $1 AND idle_expires_at > now() AND expires_at > now()`, h).
		Scan(&sess.UserID, &lastSeen, &sess.IdleExpiresAt, &sess.ExpiresAt, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, err
	}
	if now.Sub(lastSeen) >= renewAfter {
		err = s.pool.QueryRow(ctx, `UPDATE auth_sessions SET last_seen_at = now(),
			idle_expires_at = LEAST(now() + make_interval(secs => $2), expires_at)
			WHERE token_hash = $1 RETURNING idle_expires_at`, h, idle.Seconds()).Scan(&sess.IdleExpiresAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Session{}, err
		}
	}
	return sess, nil
}

// DeleteSession revokes one session. Unknown tokens are ignored.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM auth_sessions WHERE token_hash = $1`, s.hash(token))
	return err
}

// DeleteUserSessions revokes every session of userID.
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1`, userID)
	return err
}

// Purge removes expired sessions and abandoned login flows.
func (s *Store) Purge(ctx context.Context) (int64, error) {
	a, err := s.pool.Exec(ctx, `DELETE FROM auth_sessions WHERE expires_at <= now() OR idle_expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	b, err := s.pool.Exec(ctx, `DELETE FROM auth_login_flows WHERE expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	return a.RowsAffected() + b.RowsAffected(), nil
}

// Flow is an in-flight Authorization Code + PKCE login.
type Flow struct {
	State       string
	Nonce       string
	Verifier    string
	RedirectURI string
	ReturnTo    string
}

// SaveFlow stores a pending login for ttl.
func (s *Store) SaveFlow(ctx context.Context, f Flow, ttl time.Duration) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO auth_login_flows (state_hash, nonce, verifier, redirect_uri, return_to, expires_at)
		VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6))`,
		s.hash(f.State), f.Nonce, f.Verifier, f.RedirectURI, SafeReturnTo(f.ReturnTo), ttl.Seconds())
	return err
}

// TakeFlow consumes the pending login for state. A flow can be used once; expired flows are not returned.
func (s *Store) TakeFlow(ctx context.Context, state string) (Flow, error) {
	if state == "" || len(state) > 128 {
		return Flow{}, apperr.ErrNotFound
	}
	f := Flow{State: state}
	var expired bool
	err := s.pool.QueryRow(ctx, `DELETE FROM auth_login_flows WHERE state_hash = $1
		RETURNING nonce, verifier, redirect_uri, return_to, expires_at <= now()`, s.hash(state)).
		Scan(&f.Nonce, &f.Verifier, &f.RedirectURI, &f.ReturnTo, &expired)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && expired) {
		return Flow{}, apperr.ErrNotFound
	}
	return f, err
}

// Identity is the verified subset of ID-token claims SkillPilot keeps.
type Identity struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	// Picture is the provider's profile photo URL (informational; see AvatarURL).
	Picture string
}

// Normalize trims and bounds the informational fields and checks the stable key.
func (i *Identity) Normalize() error {
	i.Issuer, i.Subject = strings.TrimSpace(i.Issuer), strings.TrimSpace(i.Subject)
	if i.Issuer == "" || i.Subject == "" || len(i.Issuer) > 255 || len(i.Subject) > 255 {
		return errors.New("auth: identity needs issuer and subject")
	}
	i.Email = clip(strings.ToLower(strings.TrimSpace(i.Email)), 320)
	i.Name = clip(strings.TrimSpace(i.Name), 200)
	if len(i.Picture) > 2048 {
		i.Picture = ""
	}
	return nil
}

func clip(s string, n int) string {
	for len(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// UserFor returns the profile linked to (issuer, subject) and refreshes the informational claims.
func (s *Store) UserFor(ctx context.Context, id Identity) (int64, error) {
	var userID int64
	err := s.pool.QueryRow(ctx, `UPDATE user_identities SET email = $3, email_verified = $4, name = $5, picture = $6, last_login_at = now()
		WHERE issuer = $1 AND subject = $2 RETURNING user_id`,
		id.Issuer, id.Subject, id.Email, id.EmailVerified, id.Name, id.Picture).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, apperr.ErrNotFound
	}
	return userID, err
}

// Link attaches id to userID. If another request linked the identity first, it returns
// that profile's ID and linked=false, so the caller can discard the profile it created.
func (s *Store) Link(ctx context.Context, userID int64, id Identity) (owner int64, linked bool, err error) {
	err = s.pool.QueryRow(ctx, `INSERT INTO user_identities (user_id, issuer, subject, email, email_verified, name, picture)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (issuer, subject) DO NOTHING RETURNING user_id`,
		userID, id.Issuer, id.Subject, id.Email, id.EmailVerified, id.Name, id.Picture).Scan(&owner)
	if err == nil {
		return owner, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, false, err
	}
	owner, err = s.UserFor(ctx, id)
	return owner, false, err
}

// Relink moves the identity of fromUser to toUser (used to reset a demo account). The old
// profile and its history are kept; it simply has no identity afterwards.
func (s *Store) Relink(ctx context.Context, fromUser, toUser int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE user_identities SET user_id = $2 WHERE user_id = $1`, fromUser, toUser)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.ErrNotFound
		}
		_, err = tx.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1`, fromUser)
		return err
	})
}

// IdentityOf returns the identity linked to userID.
func (s *Store) IdentityOf(ctx context.Context, userID int64) (Identity, error) {
	var id Identity
	err := s.pool.QueryRow(ctx, `SELECT issuer, subject, email, email_verified, name, picture FROM user_identities WHERE user_id = $1`, userID).
		Scan(&id.Issuer, &id.Subject, &id.Email, &id.EmailVerified, &id.Name, &id.Picture)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, apperr.ErrNotFound
	}
	return id, err
}

// SafeReturnTo keeps only same-site relative paths, so a login can never redirect off-site.
func SafeReturnTo(p string) string {
	if p == "" || len(p) > 512 || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") ||
		strings.ContainsAny(p, "\\\r\n\t") || strings.HasPrefix(p, "/login") || strings.HasPrefix(p, "/callback") ||
		strings.HasPrefix(p, "/logout") {
		return "/"
	}
	return p
}
