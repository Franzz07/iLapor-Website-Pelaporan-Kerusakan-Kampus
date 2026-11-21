package auth

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/httpx"
)

type ctxKey string

const userContextKey ctxKey = "authenticated_user"

// DefaultTrustedProxyCIDRs covers loopback and private Docker bridge subnets where the controlled Next.js proxy runs.
var DefaultTrustedProxyCIDRs = []string{"127.0.0.1/32", "::1/128", "172.16.0.0/12"}

// ContextWithUser attaches the authenticated User to ctx.
func ContextWithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, userContextKey, u)
}

// UserFromContext retrieves the authenticated User from ctx, if present.
func UserFromContext(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(userContextKey).(User)
	return u, ok
}

// RequireAuth validates the session cookie against PostgreSQL and populates the authenticated user in context.
func RequireAuth(svc *Service, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Sesi login tidak ditemukan atau telah berakhir.", nil)
			return
		}

		user, err := svc.AuthenticateSession(r.Context(), cookie.Value)
		if err != nil {
			httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Sesi login tidak valid atau telah berakhir.", nil)
			return
		}

		ctx := ContextWithUser(r.Context(), user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireRole enforces that the request is authenticated and that the user's role is one of allowedRoles.
func RequireRole(svc *Service, allowedRoles ...string) func(http.Handler) http.Handler {
	allowedSet := make(map[string]bool, len(allowedRoles))
	for _, role := range allowedRoles {
		allowedSet[role] = true
	}

	return func(next http.Handler) http.Handler {
		roleCheck := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				httpx.WriteError(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Autentikasi diperlukan.", nil)
				return
			}
			if !allowedSet[user.Role] {
				httpx.WriteError(w, r, http.StatusForbidden, "FORBIDDEN", "Anda tidak memiliki izin untuk mengakses resource ini.", nil)
				return
			}
			next.ServeHTTP(w, r)
		})
		return RequireAuth(svc, roleCheck)
	}
}

// ValidateCSRFOrigin enforces Origin (or Referer origin) header validation for all state-changing HTTP methods
// (POST, PUT, PATCH, DELETE) to prevent Cross-Site Request Forgery on cookie-authenticated endpoints.
func ValidateCSRFOrigin(allowedOrigins []string, next http.Handler) http.Handler {
	normalizedAllowed := make(map[string]bool, len(allowedOrigins))
	for _, orig := range allowedOrigins {
		if norm := normalizeOrigin(orig); norm != "" {
			normalizedAllowed[norm] = true
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isStateChangingMethod(r.Method) {
			reqOrigin := strings.TrimSpace(r.Header.Get("Origin"))
			if reqOrigin == "" {
				reqOrigin = extractOriginFromReferer(r.Header.Get("Referer"))
			}
			normReqOrigin := normalizeOrigin(reqOrigin)
			if normReqOrigin == "" || !normalizedAllowed[normReqOrigin] {
				httpx.WriteError(w, r, http.StatusForbidden, "FORBIDDEN", "Origin request tidak diizinkan (CSRF protection).", nil)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func normalizeOrigin(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "null") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func extractOriginFromReferer(referer string) string {
	trimmed := strings.TrimSpace(referer)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// TrustedProxyChecker determines whether an immediate TCP peer (r.RemoteAddr) is a controlled reverse proxy
// allowed to supply X-Forwarded-For / X-Real-IP headers.
type TrustedProxyChecker struct {
	nets []*net.IPNet
}

// NewTrustedProxyChecker parses a list of CIDR ranges or individual IP addresses as trusted reverse proxies.
func NewTrustedProxyChecker(cidrs []string) (*TrustedProxyChecker, error) {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, raw := range cidrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "/") {
			_, ipNet, err := net.ParseCIDR(trimmed)
			if err != nil {
				return nil, fmt.Errorf("parse trusted proxy CIDR %q: %w", trimmed, err)
			}
			nets = append(nets, ipNet)
			continue
		}
		ip := net.ParseIP(trimmed)
		if ip == nil {
			return nil, fmt.Errorf("parse trusted proxy IP %q: invalid IP", trimmed)
		}
		if v4 := ip.To4(); v4 != nil {
			nets = append(nets, &net.IPNet{IP: v4, Mask: net.CIDRMask(32, 32)})
		} else {
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(128, 128)})
		}
	}
	return &TrustedProxyChecker{nets: nets}, nil
}

// MustTrustedProxyChecker parses cidrs and falls back to DefaultTrustedProxyCIDRs on empty input.
func MustTrustedProxyChecker(cidrs []string) *TrustedProxyChecker {
	if len(cidrs) == 0 {
		cidrs = DefaultTrustedProxyCIDRs
	}
	tp, err := NewTrustedProxyChecker(cidrs)
	if err != nil {
		tp, _ = NewTrustedProxyChecker(DefaultTrustedProxyCIDRs)
	}
	return tp
}

// IsTrusted reports whether peerIP belongs to any configured trusted proxy CIDR.
func (t *TrustedProxyChecker) IsTrusted(peerIP net.IP) bool {
	if t == nil || peerIP == nil {
		return false
	}
	if v4 := peerIP.To4(); v4 != nil {
		peerIP = v4
	}
	for _, n := range t.nets {
		if n.Contains(peerIP) {
			return true
		}
	}
	return false
}

// ClientIP extracts the canonical client IP from r.
//   - If r.RemoteAddr is NOT in TrustedProxyChecker, all forwarded headers (X-Forwarded-For, X-Real-IP)
//     are ignored to prevent direct header spoofing.
//   - If r.RemoteAddr IS a trusted reverse proxy (e.g. Next.js), the RIGHTMOST entry of X-Forwarded-For
//     (the hop set/appended by our controlled reverse proxy from its kernel TCP socket) is selected,
//     preventing clients from bypassing rate limiting by prepending fake IPs to X-Forwarded-For.
func (t *TrustedProxyChecker) ClientIP(r *http.Request) string {
	peerHost := extractRemoteHost(r.RemoteAddr)
	peerIP := parseNormalizedIP(peerHost)

	if peerIP == nil {
		return peerHost
	}
	if !t.IsTrusted(peerIP) {
		return peerIP.String()
	}

	// Peer is a trusted reverse proxy: inspect X-Forwarded-For from right to left.
	xffValues := r.Header.Values("X-Forwarded-For")
	if len(xffValues) > 0 {
		combined := strings.Join(xffValues, ",")
		parts := strings.Split(combined, ",")
		if len(parts) > 0 {
			rightmost := strings.TrimSpace(parts[len(parts)-1])
			if parsed := parseNormalizedIP(rightmost); parsed != nil {
				return parsed.String()
			}
		}
	}

	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if parsed := parseNormalizedIP(xri); parsed != nil {
			return parsed.String()
		}
	}

	return peerIP.String()
}

func extractRemoteHost(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	if host, _, err := net.SplitHostPort(trimmed); err == nil && host != "" {
		return host
	}
	return trimmed
}

func parseNormalizedIP(raw string) net.IP {
	trimmed := strings.TrimSpace(raw)
	// Strip IPv4-mapped IPv6 prefix if present in text form
	if strings.HasPrefix(strings.ToLower(trimmed), "::ffff:") {
		trimmed = trimmed[7:]
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

// LoginRateLimiter limits login attempts per client IP key within a fixed time window.
//
// Architectural note (MVP): LoginRateLimiter keeps rate-limit buckets in process memory, which is
// appropriate for a single API instance in our Modular Monolith deployment. If the API is ever scaled
// horizontally across multiple replicas, this limiter should be backed by shared/distributed storage
// (e.g., PostgreSQL or Redis) so attempt counters are shared across all API instances.
type LoginRateLimiter struct {
	mu             sync.Mutex
	clk            clock.Clock
	maxAttempts    int
	window         time.Duration
	trustedProxies *TrustedProxyChecker
	buckets        map[string]*rateBucket
}

type rateBucket struct {
	count   int
	resetAt time.Time
}

// NewLoginRateLimiter creates a thread-safe rate limiter using clk for deterministic testing.
func NewLoginRateLimiter(clk clock.Clock, maxAttempts int, window time.Duration) *LoginRateLimiter {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	return &LoginRateLimiter{
		clk:            clk,
		maxAttempts:    maxAttempts,
		window:         window,
		trustedProxies: MustTrustedProxyChecker(DefaultTrustedProxyCIDRs),
		buckets:        make(map[string]*rateBucket),
	}
}

// SetTrustedProxies configures the trusted reverse proxy checker used to resolve client IPs.
func (l *LoginRateLimiter) SetTrustedProxies(tp *TrustedProxyChecker) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if tp != nil {
		l.trustedProxies = tp
	}
}

// TrustedProxies returns the configured TrustedProxyChecker.
func (l *LoginRateLimiter) TrustedProxies() *TrustedProxyChecker {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.trustedProxies
}

// Allow checks and increments the attempt counter for key.
func (l *LoginRateLimiter) Allow(key string) (allowed bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.clk.Now()
	b, exists := l.buckets[key]
	if !exists || !now.Before(b.resetAt) {
		l.buckets[key] = &rateBucket{
			count:   1,
			resetAt: now.Add(l.window),
		}
		return true, 0
	}

	if b.count >= l.maxAttempts {
		rem := b.resetAt.Sub(now)
		if rem < time.Second {
			rem = time.Second
		}
		return false, rem
	}

	b.count++
	return true, 0
}

// Middleware wraps a login handler with rate limiting per resolved client IP.
func (l *LoginRateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tp := l.TrustedProxies()
		key := tp.ClientIP(r)
		allowed, retryAfter := l.Allow(key)
		if !allowed {
			secs := int(retryAfter.Seconds())
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			httpx.WriteError(w, r, http.StatusTooManyRequests, "RATE_LIMITED",
				"Terlalu banyak percobaan login. Silakan coba lagi beberapa saat lagi.", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ClientIP extracts the client IP using DefaultTrustedProxyCIDRs.
func ClientIP(r *http.Request) string {
	return MustTrustedProxyChecker(DefaultTrustedProxyCIDRs).ClientIP(r)
}
