package httpapi

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/auth"
	"github.com/Swastik221/Exit/backend/internal/domain"
)

// ---- identity -------------------------------------------------------------------

// identity returns the wallet this request may act for.
//
// With authentication enabled (production) the wallet comes ONLY from the
// verified session. A client-supplied wallet (path, query or body) is
// optional, but if present it must match the session wallet (else 403).
// Without an auth service (local development, EXIT_AUTH_REQUIRED=false) the
// claimed wallet is trusted after validation, as in M1-M3.
func (s *Server) identity(r *http.Request, claimed string) (string, error) {
	if s.auth == nil {
		if err := domain.ValidateAddress(claimed); err != nil {
			return "", badRequest("wallet: " + err.Error())
		}
		return claimed, nil
	}
	sess, err := s.session(r)
	if err != nil {
		return "", err
	}
	if claimed != "" && claimed != sess.Wallet {
		return "", forbidden("this session belongs to a different wallet")
	}
	return sess.Wallet, nil
}

func (s *Server) pathIdentity(r *http.Request) (string, error) {
	return s.identity(r, r.PathValue("pubkey"))
}

// optionalIdentity is for public endpoints that add wallet-specific detail
// when the caller is signed in (or, in development, names a wallet).
func (s *Server) optionalIdentity(r *http.Request) string {
	if s.auth == nil {
		if w := r.URL.Query().Get("wallet"); domain.ValidateAddress(w) == nil {
			return w
		}
		return ""
	}
	if sess, err := s.session(r); err == nil {
		return sess.Wallet
	}
	return ""
}

func (s *Server) session(r *http.Request) (auth.Session, error) {
	token, ok := bearer(r)
	if !ok {
		return auth.Session{}, unauthorized("sign in with your wallet: missing bearer token")
	}
	sess, err := s.auth.Authenticate(r.Context(), token)
	if err != nil {
		return auth.Session{}, unauthorized("session expired or invalid; sign in again")
	}
	return sess, nil
}

func bearer(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 8 || !strings.EqualFold(h[:7], "Bearer ") {
		return "", false
	}
	t := strings.TrimSpace(h[7:])
	return t, t != ""
}

func unauthorized(msg string) *APIError {
	return &APIError{Status: http.StatusUnauthorized, Code: CodeUnauthorized, Message: msg}
}

func forbidden(msg string) *APIError {
	return &APIError{Status: http.StatusForbidden, Code: CodeForbidden, Message: msg}
}

// ---- auth endpoints ----------------------------------------------------------------

type ChallengeRequest struct {
	Wallet string `json:"wallet"`
}

func (s *Server) authChallenge(w http.ResponseWriter, r *http.Request) error {
	if s.auth == nil {
		return notConfigured("wallet authentication is disabled (EXIT_AUTH_REQUIRED=false)")
	}
	var req ChallengeRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	ch, err := s.auth.Challenge(r.Context(), req.Wallet)
	switch {
	case errors.Is(err, auth.ErrInvalidWallet):
		return badRequest("wallet: invalid Solana address")
	case errors.Is(err, auth.ErrTooManyNonces):
		return &APIError{Status: http.StatusTooManyRequests, Code: CodeRateLimited, Message: err.Error()}
	case err != nil:
		return err
	}
	writeJSON(w, http.StatusOK, ch)
	return nil
}

type VerifyRequest struct {
	Wallet    string `json:"wallet"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"` // base58 ed25519 signature of the challenge message bytes
}

func (s *Server) authVerify(w http.ResponseWriter, r *http.Request) error {
	if s.auth == nil {
		return notConfigured("wallet authentication is disabled (EXIT_AUTH_REQUIRED=false)")
	}
	var req VerifyRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	iss, err := s.auth.Verify(r.Context(), req.Wallet, req.Nonce, req.Signature)
	switch {
	case errors.Is(err, auth.ErrInvalidWallet):
		return badRequest("wallet: invalid Solana address")
	case errors.Is(err, auth.ErrInvalidSignature), errors.Is(err, auth.ErrNonceInvalid):
		s.log.Info("sign-in rejected", "reason", err.Error()) // no wallet/signature in logs
		return unauthorized(err.Error())
	case err != nil:
		return err
	}
	writeJSON(w, http.StatusOK, iss)
	return nil
}

type SessionResponse struct {
	Wallet    string    `json:"wallet"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Server) authSession(w http.ResponseWriter, r *http.Request) error {
	if s.auth == nil {
		return notConfigured("wallet authentication is disabled")
	}
	sess, err := s.session(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, SessionResponse{Wallet: sess.Wallet, ExpiresAt: sess.ExpiresAt})
	return nil
}

func (s *Server) authLogout(w http.ResponseWriter, r *http.Request) error {
	if s.auth == nil {
		return notConfigured("wallet authentication is disabled")
	}
	token, ok := bearer(r)
	if !ok {
		return unauthorized("missing bearer token")
	}
	if err := s.auth.Logout(r.Context(), token); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- rate limiting --------------------------------------------------------------------

// ipLimiter is a per-client token bucket. Client identity is the TCP peer
// address; X-Forwarded-For is honoured only when trustProxy is set (behind a
// reverse proxy you control), otherwise it could be spoofed.
type ipLimiter struct {
	mu         sync.Mutex
	capacity   float64
	perSecond  float64
	trustProxy bool
	now        func() time.Time
	buckets    map[string]*bucket
	lastSweep  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newIPLimiter(perMinute int, burst int, trustProxy bool, now func() time.Time) *ipLimiter {
	return &ipLimiter{capacity: float64(burst), perSecond: float64(perMinute) / 60, trustProxy: trustProxy, now: now, buckets: map[string]*bucket{}}
}

func (l *ipLimiter) allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastSweep) > 10*time.Minute { // bound memory
		for k, b := range l.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.capacity, last: now}
		l.buckets[key] = b
	}
	b.tokens = minf(l.capacity, b.tokens+now.Sub(b.last).Seconds()*l.perSecond)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / l.perSecond * float64(time.Second))
}

func (l *ipLimiter) clientKey(r *http.Request) string {
	if l.trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) limited(h handlerFunc) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		if ok, wait := s.authLimiter.allow(s.authLimiter.clientKey(r)); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			return &APIError{Status: http.StatusTooManyRequests, Code: CodeRateLimited, Message: "too many sign-in attempts; slow down"}
		}
		return h(w, r)
	}
}

func minf(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
