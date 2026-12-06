package auth_test

import (
	"context"
	"testing"
	"time"

	"skillpilot/internal/auth"
	"skillpilot/internal/testdb"
)

func TestSessionLifecycle(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (display_name) VALUES ('A') RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	s := auth.NewStore(pool, []byte("0123456789abcdef0123456789abcdef"))

	token, sess, err := s.CreateSession(ctx, uid, time.Hour, 24*time.Hour)
	if err != nil || sess.UserID != uid || !sess.IdleExpiresAt.Before(sess.ExpiresAt) {
		t.Fatalf("create: %+v %v", sess, err)
	}
	var stored []byte
	_ = pool.QueryRow(ctx, `SELECT token_hash FROM auth_sessions`).Scan(&stored)
	if string(stored) == token || len(stored) != 32 {
		t.Fatal("only a keyed hash of the token may be stored")
	}
	if got, err := s.Session(ctx, token, time.Hour); err != nil || got.UserID != uid {
		t.Fatalf("lookup: %+v %v", got, err)
	}
	other := auth.NewStore(pool, []byte("ffffffffffffffffffffffffffffffff"))
	if _, err := other.Session(ctx, token, time.Hour); err != auth.ErrNoSession {
		t.Fatal("a token must not validate under a different SESSION_SECRET")
	}

	// The idle expiry slides forward but never past the absolute expiry.
	_, _ = pool.Exec(ctx, `UPDATE auth_sessions SET last_seen_at = now() - interval '1 hour', expires_at = now() + interval '10 minutes'`)
	got, err := s.Session(ctx, token, time.Hour)
	if err != nil || got.IdleExpiresAt.After(got.ExpiresAt) {
		t.Fatalf("renewal exceeded absolute expiry: %+v %v", got, err)
	}
	_, _ = pool.Exec(ctx, `UPDATE auth_sessions SET expires_at = now() - interval '1 second', idle_expires_at = now() - interval '1 second'`)
	if _, err := s.Session(ctx, token, time.Hour); err != auth.ErrNoSession {
		t.Fatal("expired session accepted")
	}
	if n, err := s.Purge(ctx); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}

	token, _, _ = s.CreateSession(ctx, uid, time.Hour, time.Hour)
	if err := s.DeleteSession(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, token, time.Hour); err != auth.ErrNoSession {
		t.Fatal("deleted session accepted")
	}
}

func TestFlowIsSingleUseAndExpires(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	s := auth.NewStore(pool, []byte("0123456789abcdef0123456789abcdef"))
	f := auth.Flow{State: "st", Nonce: "n", Verifier: "v", RedirectURI: "http://x/callback", ReturnTo: "//evil"}
	if err := s.SaveFlow(ctx, f, time.Minute); err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeFlow(ctx, "st")
	if err != nil || got.Nonce != "n" || got.ReturnTo != "/" {
		t.Fatalf("take: %+v %v", got, err)
	}
	if _, err := s.TakeFlow(ctx, "st"); err == nil {
		t.Fatal("a flow must be single use")
	}
	_ = s.SaveFlow(ctx, auth.Flow{State: "old", Nonce: "n", Verifier: "v", RedirectURI: "r"}, time.Minute)
	_, _ = pool.Exec(ctx, `UPDATE auth_login_flows SET expires_at = now() - interval '1 second'`)
	if _, err := s.TakeFlow(ctx, "old"); err == nil {
		t.Fatal("expired flow accepted")
	}
}

func TestIdentityLinkIsStableAndRaceSafe(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	s := auth.NewStore(pool, []byte("0123456789abcdef0123456789abcdef"))
	var a, b int64
	_ = pool.QueryRow(ctx, `INSERT INTO users (display_name) VALUES ('A') RETURNING id`).Scan(&a)
	_ = pool.QueryRow(ctx, `INSERT INTO users (display_name) VALUES ('B') RETURNING id`).Scan(&b)
	id := auth.Identity{Issuer: "https://t/", Subject: "auth0|1", Email: "a@x.com", EmailVerified: true}

	if owner, linked, err := s.Link(ctx, a, id); err != nil || !linked || owner != a {
		t.Fatalf("link: %d %v %v", owner, linked, err)
	}
	// A parallel first login for the same identity must resolve to the existing profile.
	if owner, linked, err := s.Link(ctx, b, id); err != nil || linked || owner != a {
		t.Fatalf("second link: %d %v %v", owner, linked, err)
	}
	// Same email but different subject is a different account.
	if _, err := s.UserFor(ctx, auth.Identity{Issuer: "https://t/", Subject: "google|9", Email: "a@x.com"}); err == nil {
		t.Fatal("identities must be matched by issuer+subject, never by email")
	}
	if got, err := s.UserFor(ctx, id); err != nil || got != a {
		t.Fatalf("lookup: %d %v", got, err)
	}
}

func TestSafeReturnTo(t *testing.T) {
	for in, want := range map[string]string{
		"/roadmap?x=1": "/roadmap?x=1", "": "/", "https://evil": "/", "//evil": "/", "/\\evil": "/",
		"/login": "/", "/callback?code=1": "/", "roadmap": "/", "/a\r\nb": "/",
	} {
		if got := auth.SafeReturnTo(in); got != want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", in, got, want)
		}
	}
}
