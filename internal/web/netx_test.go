package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"skillpilot/internal/config"
)

func TestToastHeaderIsASCII(t *testing.T) {
	h := toastHeader("Docker saved — gaps recalculated 🎉", "info")
	for _, r := range h {
		if r > 127 {
			t.Fatalf("non-ASCII in header: %q", h)
		}
	}
	var v map[string]map[string]string
	if err := json.Unmarshal([]byte(h), &v); err != nil || v["toast"]["msg"] != "Docker saved — gaps recalculated 🎉" {
		t.Fatalf("round trip failed: %v %v", v, err)
	}
}

func TestProxyAwareTrustsOnlyConfiguredPeers(t *testing.T) {
	p := proxyAware{trusted: []netip.Prefix{netip.MustParsePrefix("100.94.122.75/32")}}
	var origin, ip string
	h := p.handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, ip = requestOrigin(r), clientIP(r)
	}))
	cases := []struct {
		name, remote, proto, xff, wantOrigin, wantIP string
	}{
		{"trusted proxy", "100.94.122.75:5000", "https", "203.0.113.9", "https://app.example.com", "203.0.113.9"},
		{"spoofed by client", "198.51.100.7:5000", "https", "203.0.113.9", "http://app.example.com", "198.51.100.7"},
		{"forged leftmost hop", "100.94.122.75:5000", "https", "1.2.3.4, 203.0.113.9", "https://app.example.com", "203.0.113.9"},
		{"garbage proto ignored", "100.94.122.75:5000", "gopher", "", "http://app.example.com", "100.94.122.75"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://app.example.com/", nil)
			req.RemoteAddr = c.remote
			req.Header.Set("X-Forwarded-Proto", c.proto)
			if c.xff != "" {
				req.Header.Set("X-Forwarded-For", c.xff)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if origin != c.wantOrigin || ip != c.wantIP {
				t.Fatalf("got origin=%s ip=%s, want %s %s", origin, ip, c.wantOrigin, c.wantIP)
			}
		})
	}
}

func TestEnforceOriginInProduction(t *testing.T) {
	cfg, err := config.LoadFrom(func(k string) string {
		return map[string]string{
			"APP_ENV": "production", "APP_BASE_URL": "https://app.example.com", "SESSION_SECRET": "0123456789abcdef0123456789abcdef",
			"AUTH0_DOMAIN": "tenant.example.com", "AUTH0_CLIENT_ID": "id", "AUTH0_CLIENT_SECRET": "secret",
			"TRUSTED_PROXIES": "192.0.2.1",
		}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	h := proxyAware{trusted: cfg.TrustedProxies}.handler(enforceOrigin(cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})))

	req := httptest.NewRequest(http.MethodGet, "http://app.example.com/roadmap?x=1", nil)
	req.RemoteAddr = "192.0.2.1:1"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "https://app.example.com/roadmap?x=1" {
		t.Fatalf("plain HTTP must redirect to HTTPS: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("HTTPS via trusted proxy must pass with HSTS: %d", rec.Code)
	}

	health := httptest.NewRequest(http.MethodGet, "http://10.0.0.5:8080/healthz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, health)
	if rec.Code != http.StatusOK {
		t.Fatalf("health check must work on any origin, got %d", rec.Code)
	}
}

func TestRateLimiterRefills(t *testing.T) {
	now := time.Unix(0, 0)
	l := newRateLimiter(60, 2)
	l.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if ok, _ := l.allow("a"); !ok {
			t.Fatalf("burst request %d rejected", i)
		}
	}
	ok, wait := l.allow("a")
	if ok || wait <= 0 {
		t.Fatalf("third request must be limited, got ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.allow("b"); !ok {
		t.Fatal("other keys are independent")
	}
	now = now.Add(time.Second)
	if ok, _ := l.allow("a"); !ok {
		t.Fatal("bucket must refill over time")
	}
}
