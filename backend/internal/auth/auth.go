// Package auth implements Sign-In With Solana (SIWS) wallet authentication.
//
// Flow:
//  1. Challenge: the server creates a random single-use nonce and the exact
//     message to sign (domain, URI, wallet, chain, nonce, issued-at, expiry).
//  2. The wallet signs those message bytes on the user's device.
//  3. Verify: the server checks the ed25519 signature against the STORED
//     message (the client cannot change what was signed), consumes the nonce
//     atomically, and issues a short-lived opaque session token.
//
// The backend stores no private keys and no signing secrets: nonces are
// random, session tokens are random and only their SHA-256 hash is stored.
package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/solana"
)

var (
	ErrInvalidWallet    = errors.New("invalid wallet address")
	ErrInvalidSignature = errors.New("signature does not verify for this wallet and message")
	ErrNonceInvalid     = errors.New("nonce is unknown, expired, already used, or issued for another wallet")
	ErrSessionInvalid   = errors.New("session is missing, expired or revoked")
	ErrTooManyNonces    = errors.New("too many outstanding sign-in requests for this wallet")
)

type Config struct {
	Domain     string        // RFC 4501 authority the user is signing in to, e.g. "exit.app"
	URI        string        // audience URI, e.g. "https://exit.app"
	Statement  string        // human-readable statement shown in the wallet
	ChainID    string        // "mainnet" | "devnet" | ...
	NonceTTL   time.Duration // default 5m
	SessionTTL time.Duration // default 12h
	// MaxOutstandingNonces caps unused, unexpired nonces per wallet (anti-flooding).
	MaxOutstandingNonces int
}

func (c *Config) defaults() {
	if c.NonceTTL <= 0 {
		c.NonceTTL = 5 * time.Minute
	}
	if c.SessionTTL <= 0 {
		c.SessionTTL = 12 * time.Hour
	}
	if c.Statement == "" {
		c.Statement = "Sign in to EXIT. This request does not trigger a blockchain transaction or cost any fees."
	}
	if c.ChainID == "" {
		c.ChainID = "mainnet"
	}
	if c.MaxOutstandingNonces <= 0 {
		c.MaxOutstandingNonces = 5
	}
}

// Nonce is a stored sign-in challenge.
type Nonce struct {
	Value     string
	Wallet    string
	Message   string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// Session is an authenticated wallet session (only the token hash is stored).
type Session struct {
	TokenHash string
	Wallet    string
	CreatedAt time.Time
	ExpiresAt time.Time
}

type Store interface {
	CreateNonce(ctx context.Context, n Nonce) error
	CountOutstandingNonces(ctx context.Context, wallet string, now time.Time) (int, error)
	// ConsumeNonce atomically marks the nonce used if it exists, belongs to
	// wallet, is unused and unexpired. It returns ErrNonceInvalid otherwise.
	ConsumeNonce(ctx context.Context, value, wallet string, now time.Time) (Nonce, error)
	GetNonce(ctx context.Context, value string) (Nonce, error)
	CreateSession(ctx context.Context, s Session) error
	SessionByHash(ctx context.Context, hash string, now time.Time) (Session, error)
	RevokeSession(ctx context.Context, hash string, now time.Time) error
	PruneAuth(ctx context.Context, now time.Time) (int64, error)
}

type Service struct {
	store Store
	cfg   Config
	now   func() time.Time

	pruneMu   sync.Mutex
	lastPrune time.Time
}

func NewService(st Store, cfg Config, now func() time.Time) *Service {
	cfg.defaults()
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, cfg: cfg, now: now}
}

func (s *Service) Config() Config { return s.cfg }

// Challenge is returned to the client: it must sign Message exactly.
type Challenge struct {
	Nonce     string    `json:"nonce"`
	Message   string    `json:"message"`
	IssuedAt  time.Time `json:"issuedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	Domain    string    `json:"domain"`
	URI       string    `json:"uri"`
	ChainID   string    `json:"chainId"`
}

func (s *Service) Challenge(ctx context.Context, wallet string) (Challenge, error) {
	if _, err := solana.DecodePublicKey(wallet); err != nil {
		return Challenge{}, ErrInvalidWallet
	}
	s.maybePrune(ctx)
	now := s.now().UTC().Truncate(time.Second)
	n, err := s.store.CountOutstandingNonces(ctx, wallet, now)
	if err != nil {
		return Challenge{}, err
	}
	if n >= s.cfg.MaxOutstandingNonces {
		return Challenge{}, ErrTooManyNonces
	}
	nonce, err := randomHex(16)
	if err != nil {
		return Challenge{}, err
	}
	exp := now.Add(s.cfg.NonceTTL)
	msg := BuildMessage(s.cfg, wallet, nonce, now, exp)
	if err := s.store.CreateNonce(ctx, Nonce{Value: nonce, Wallet: wallet, Message: msg, IssuedAt: now, ExpiresAt: exp}); err != nil {
		return Challenge{}, err
	}
	return Challenge{Nonce: nonce, Message: msg, IssuedAt: now, ExpiresAt: exp, Domain: s.cfg.Domain, URI: s.cfg.URI, ChainID: s.cfg.ChainID}, nil
}

// BuildMessage renders a Sign-In With Solana message (CAIP-122 / EIP-4361 layout).
func BuildMessage(cfg Config, wallet, nonce string, issuedAt, expiresAt time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s wants you to sign in with your Solana account:\n%s\n\n%s\n\n", cfg.Domain, wallet, cfg.Statement)
	fmt.Fprintf(&b, "URI: %s\nVersion: 1\nChain ID: %s\nNonce: %s\n", cfg.URI, cfg.ChainID, nonce)
	fmt.Fprintf(&b, "Issued At: %s\nExpiration Time: %s", issuedAt.UTC().Format(time.RFC3339), expiresAt.UTC().Format(time.RFC3339))
	return b.String()
}

// Issued is a new session; Token is shown to the client exactly once.
type Issued struct {
	Token     string    `json:"token"`
	Wallet    string    `json:"wallet"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Verify checks the signature over the stored challenge message, consumes the
// nonce (single use, race-safe), and issues a session.
func (s *Service) Verify(ctx context.Context, wallet, nonce, signatureB58 string) (Issued, error) {
	pub, err := solana.DecodePublicKey(wallet)
	if err != nil {
		return Issued{}, ErrInvalidWallet
	}
	sig, err := solana.DecodeBase58(signatureB58)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Issued{}, ErrInvalidSignature
	}
	stored, err := s.store.GetNonce(ctx, nonce)
	if err != nil || stored.Wallet != wallet {
		return Issued{}, ErrNonceInvalid
	}
	// Verify against the server-stored message: the client never supplies it.
	if !ed25519.Verify(ed25519.PublicKey(pub), []byte(stored.Message), sig) {
		return Issued{}, ErrInvalidSignature
	}
	now := s.now().UTC()
	if _, err := s.store.ConsumeNonce(ctx, nonce, wallet, now); err != nil {
		return Issued{}, ErrNonceInvalid // expired, replayed, or lost a concurrent race
	}
	raw, err := randomBytes(32)
	if err != nil {
		return Issued{}, err
	}
	token := "exs_" + base64.RawURLEncoding.EncodeToString(raw)
	exp := now.Add(s.cfg.SessionTTL).Truncate(time.Second)
	if err := s.store.CreateSession(ctx, Session{TokenHash: HashToken(token), Wallet: wallet, CreatedAt: now, ExpiresAt: exp}); err != nil {
		return Issued{}, err
	}
	return Issued{Token: token, Wallet: wallet, ExpiresAt: exp}, nil
}

// Authenticate resolves a bearer token to its wallet.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	if !strings.HasPrefix(token, "exs_") || len(token) > 128 {
		return Session{}, ErrSessionInvalid
	}
	sess, err := s.store.SessionByHash(ctx, HashToken(token), s.now().UTC())
	if err != nil {
		return Session{}, ErrSessionInvalid
	}
	return sess, nil
}

// Logout revokes the session for token (idempotent).
func (s *Service) Logout(ctx context.Context, token string) error {
	return s.store.RevokeSession(ctx, HashToken(token), s.now().UTC())
}

// HashToken is the stored form of a session token.
func HashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (s *Service) maybePrune(ctx context.Context) {
	s.pruneMu.Lock()
	due := s.now().Sub(s.lastPrune) > 10*time.Minute
	if due {
		s.lastPrune = s.now()
	}
	s.pruneMu.Unlock()
	if due {
		_, _ = s.store.PruneAuth(ctx, s.now().UTC())
	}
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

func randomHex(n int) (string, error) {
	b, err := randomBytes(n)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
