package export

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"skillpilot/internal/apperr"
)

// Shares manages read-only roadmap share links. Tokens are random 32-byte values; only their
// HMAC (keyed with the server secret) is stored, so a database leak reveals no working link.
type Shares struct {
	pool *pgxpool.Pool
	key  []byte
}

// NewShares creates a share store. key must be the server's session secret (or another secret).
func NewShares(pool *pgxpool.Pool, key []byte) *Shares { return &Shares{pool: pool, key: key} }

// Share describes userID's current link, without the token (which is shown only once).
type Share struct {
	Active   bool
	ShowName bool
}

func (s *Shares) hash(token string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("roadmap-share:" + token))
	return m.Sum(nil)
}

// Create replaces userID's link with a new one and returns its token. The previous link stops working.
func (s *Shares) Create(ctx context.Context, userID int64, showName bool) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	_, err := s.pool.Exec(ctx, `INSERT INTO roadmap_shares (user_id, token_hash, show_name) VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash, show_name = EXCLUDED.show_name, created_at = now()`,
		userID, s.hash(token), showName)
	return token, err
}

// Get reports whether userID has an active link.
func (s *Shares) Get(ctx context.Context, userID int64) (Share, error) {
	var sh Share
	err := s.pool.QueryRow(ctx, `SELECT show_name FROM roadmap_shares WHERE user_id = $1`, userID).Scan(&sh.ShowName)
	if errors.Is(err, pgx.ErrNoRows) {
		return Share{}, nil
	}
	sh.Active = err == nil
	return sh, err
}

// Revoke deletes userID's link.
func (s *Shares) Revoke(ctx context.Context, userID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM roadmap_shares WHERE user_id = $1`, userID)
	return err
}

// Resolve returns the owner of token. Unknown, malformed and revoked tokens are all ErrNotFound.
func (s *Shares) Resolve(ctx context.Context, token string) (userID int64, showName bool, err error) {
	if len(token) != 43 {
		return 0, false, apperr.ErrNotFound
	}
	err = s.pool.QueryRow(ctx, `SELECT user_id, show_name FROM roadmap_shares WHERE token_hash = $1`, s.hash(token)).
		Scan(&userID, &showName)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, apperr.ErrNotFound
	}
	return userID, showName, err
}
