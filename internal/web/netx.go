package web

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"skillpilot/internal/config"
)

// proxyAware resolves the client's real scheme, origin and IP. Forwarded headers are
// honoured only when the TCP peer is in TRUSTED_PROXIES; from anyone else they are ignored.
type proxyAware struct {
	trusted []netip.Prefix
}

func (p proxyAware) trustedPeer(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	addr = addr.Unmap()
	for _, pre := range p.trusted {
		if pre.Contains(addr) {
			return addr, true
		}
	}
	return addr, false
}

func (p proxyAware) handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, trusted := p.trustedPeer(r)
		scheme, host, ip := "http", r.Host, peer.String()
		if r.TLS != nil {
			scheme = "https"
		}
		if trusted {
			if v := firstValue(r.Header.Get("X-Forwarded-Proto")); v == "https" || v == "http" {
				scheme = v
			}
			if v := firstValue(r.Header.Get("X-Forwarded-Host")); v != "" && validHost(v) {
				host = v
				r.Host = v
			}
			ip = p.clientIP(r.Header.Values("X-Forwarded-For"), peer)
		}
		ctx := context.WithValue(r.Context(), originKey, scheme+"://"+strings.ToLower(host))
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, clientIPKey, ip)))
	})
}

// clientIP walks X-Forwarded-For from the right and returns the first hop that is not a trusted proxy.
func (p proxyAware) clientIP(values []string, peer netip.Addr) string {
	var hops []string
	for _, v := range values {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		a = a.Unmap()
		isProxy := false
		for _, pre := range p.trusted {
			isProxy = isProxy || pre.Contains(a)
		}
		if !isProxy {
			return a.String()
		}
	}
	return peer.String()
}

func firstValue(v string) string {
	v, _, _ = strings.Cut(v, ",")
	return strings.ToLower(strings.TrimSpace(v))
}

func validHost(h string) bool {
	if len(h) > 255 || strings.ContainsAny(h, "/\\@ \t\r\n") {
		return false
	}
	_, _, err := net.SplitHostPort(h)
	return err == nil || !strings.Contains(h, ":")
}

// requestOrigin is the origin the browser used, e.g. https://skillpilot.example.com.
func requestOrigin(r *http.Request) string {
	if o, ok := r.Context().Value(originKey).(string); ok {
		return o
	}
	return "http://" + r.Host
}

func clientIP(r *http.Request) string {
	if ip, ok := r.Context().Value(clientIPKey).(string); ok {
		return ip
	}
	return r.RemoteAddr
}

// publicOrigin returns the request's origin when it is an allowed one, else the canonical origin.
func publicOrigin(cfg config.Config, r *http.Request) string {
	if o := requestOrigin(r); cfg.OriginAllowed(o) {
		return o
	}
	return cfg.CanonicalOrigin()
}

// enforceOrigin (production only) redirects requests that did not arrive on an allowed origin,
// e.g. plain HTTP or a raw IP, to the canonical HTTPS URL, and sends HSTS on HTTPS responses.
// The health check stays reachable on any origin for container and proxy probes.
func enforceOrigin(cfg config.Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !cfg.Production() {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := requestOrigin(r)
			if r.URL.Path != "/healthz" && !cfg.OriginAllowed(origin) {
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					http.Redirect(w, r, cfg.CanonicalOrigin()+r.URL.RequestURI(), http.StatusPermanentRedirect)
					return
				}
				http.Error(w, "Use "+cfg.CanonicalOrigin(), http.StatusMisdirectedRequest)
				return
			}
			if strings.HasPrefix(origin, "https://") {
				w.Header().Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// rateLimiter is a small in-memory token bucket keyed by client (IP or user).
// It protects the sign-in and LLM-backed endpoints of a single instance.
type rateLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	buckets map[string]*bucket
	now     func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(perMinute, burst int) *rateLimiter {
	return &rateLimiter{rate: float64(perMinute) / 60, burst: float64(burst), buckets: map[string]*bucket{}, now: time.Now}
}

// allow takes a token for key; when empty it returns the wait before the next token.
func (l *rateLimiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
}

// limit applies l per signed-in user, or per client IP for anonymous requests.
func (s *Server) limit(l *rateLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := "ip:" + clientIP(r)
			if id, ok := userID(r.Context()); ok {
				key = "u:" + strconv.FormatInt(id, 10)
			}
			if ok, wait := l.allow(key); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				msg := "Too many requests. Please wait a moment and try again."
				switch {
				case isJSON(r):
					writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": msg})
				case isHTMX(r):
					w.Header().Set("HX-Trigger", toastHeader(msg, "error"))
					w.Header().Set("HX-Reswap", "none")
					w.WriteHeader(http.StatusTooManyRequests)
				default:
					http.Error(w, msg, http.StatusTooManyRequests)
				}
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
