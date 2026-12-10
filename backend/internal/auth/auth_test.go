package auth_test

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/auth"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type rig struct {
	svc   *auth.Service
	now   time.Time
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	addr  string
	store *store.Store
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	pub, priv, _ := ed25519.GenerateKey(nil)
	r := &rig{now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC), pub: pub, priv: priv, addr: solana.EncodeBase58(pub), store: st}
	r.svc = auth.NewService(st, auth.Config{Domain: "exit.example", URI: "https://exit.example", NonceTTL: 5 * time.Minute, SessionTTL: time.Hour},
		func() time.Time { return r.now })
	return r
}

func (r *rig) sign(msg string, key ed25519.PrivateKey) string {
	return solana.EncodeBase58(ed25519.Sign(key, []byte(msg)))
}

func (r *rig) signIn(t *testing.T) auth.Issued {
	t.Helper()
	ch, err := r.svc.Challenge(context.Background(), r.addr)
	if err != nil {
		t.Fatal(err)
	}
	iss, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, r.sign(ch.Message, r.priv))
	if err != nil {
		t.Fatal(err)
	}
	return iss
}

func TestMessageBindsDomainWalletNonceTimesAndAudience(t *testing.T) {
	r := newRig(t)
	ch, err := r.svc.Challenge(context.Background(), r.addr)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"exit.example wants you to sign in with your Solana account:\n" + r.addr + "\n",
		"URI: https://exit.example\n", "Version: 1\n", "Chain ID: mainnet\n", "Nonce: " + ch.Nonce + "\n",
		"Issued At: 2026-12-10T12:00:00Z\n", "Expiration Time: 2026-12-10T12:05:00Z",
	} {
		if !strings.Contains(ch.Message, want) {
			t.Fatalf("message missing %q:\n%s", want, ch.Message)
		}
	}
	if len(ch.Nonce) != 32 {
		t.Fatalf("nonce should be 128 random bits (32 hex chars): %q", ch.Nonce)
	}
	ch2, _ := r.svc.Challenge(context.Background(), r.addr)
	if ch2.Nonce == ch.Nonce {
		t.Fatal("nonces must be unique")
	}
}

func TestSignInAuthenticateLogout(t *testing.T) {
	r := newRig(t)
	iss := r.signIn(t)
	if !strings.HasPrefix(iss.Token, "exs_") || iss.Wallet != r.addr || !iss.ExpiresAt.Equal(r.now.Add(time.Hour)) {
		t.Fatalf("issued = %+v", iss)
	}
	sess, err := r.svc.Authenticate(context.Background(), iss.Token)
	if err != nil || sess.Wallet != r.addr {
		t.Fatalf("authenticate = %+v %v", sess, err)
	}
	if sess.TokenHash == iss.Token || sess.TokenHash != auth.HashToken(iss.Token) {
		t.Fatal("only the token hash may be stored")
	}
	if err := r.svc.Logout(context.Background(), iss.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Authenticate(context.Background(), iss.Token); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("revoked session still valid: %v", err)
	}
	if err := r.svc.Logout(context.Background(), iss.Token); err != nil {
		t.Fatal("logout must be idempotent")
	}
}

func TestReplayIsRejected(t *testing.T) {
	r := newRig(t)
	ch, _ := r.svc.Challenge(context.Background(), r.addr)
	sig := r.sign(ch.Message, r.priv)
	if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, sig); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, sig); !errors.Is(err, auth.ErrNonceInvalid) {
		t.Fatalf("replayed signature accepted: %v", err)
	}
}

func TestWrongWalletAndTamperedSignatures(t *testing.T) {
	r := newRig(t)
	ch, _ := r.svc.Challenge(context.Background(), r.addr)
	otherPub, otherPriv, _ := ed25519.GenerateKey(nil)

	// Signed by a different key, claiming our wallet.
	if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, r.sign(ch.Message, otherPriv)); !errors.Is(err, auth.ErrInvalidSignature) {
		t.Fatalf("wrong signer: %v", err)
	}
	// Our nonce, presented by another wallet with its own valid signature.
	if _, err := r.svc.Verify(context.Background(), solana.EncodeBase58(otherPub), ch.Nonce, r.sign(ch.Message, otherPriv)); !errors.Is(err, auth.ErrNonceInvalid) {
		t.Fatalf("nonce stolen by other wallet: %v", err)
	}
	// Valid signature over a DIFFERENT message (e.g. attacker-chosen domain).
	forged := strings.Replace(ch.Message, "exit.example", "evil.example", 1)
	if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, r.sign(forged, r.priv)); !errors.Is(err, auth.ErrInvalidSignature) {
		t.Fatalf("signature over altered message accepted: %v", err)
	}
	// Malformed signatures.
	for _, bad := range []string{"", "not-base58!", solana.EncodeBase58([]byte("short")), strings.Repeat("1", 100)} {
		if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, bad); !errors.Is(err, auth.ErrInvalidSignature) {
			t.Fatalf("malformed signature %q: %v", bad, err)
		}
	}
	// None of the failures consumed the nonce: the real owner can still sign in.
	if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, r.sign(ch.Message, r.priv)); err != nil {
		t.Fatalf("failed attempts must not burn the owner's nonce: %v", err)
	}
	if _, err := r.svc.Challenge(context.Background(), "not-a-wallet"); !errors.Is(err, auth.ErrInvalidWallet) {
		t.Fatalf("invalid wallet challenge: %v", err)
	}
	if _, err := r.svc.Verify(context.Background(), r.addr, "unknown-nonce", r.sign(ch.Message, r.priv)); !errors.Is(err, auth.ErrNonceInvalid) {
		t.Fatalf("unknown nonce: %v", err)
	}
}

func TestExpiredNonceAndSession(t *testing.T) {
	r := newRig(t)
	ch, _ := r.svc.Challenge(context.Background(), r.addr)
	r.now = r.now.Add(5*time.Minute + time.Second)
	if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, r.sign(ch.Message, r.priv)); !errors.Is(err, auth.ErrNonceInvalid) {
		t.Fatalf("expired nonce accepted: %v", err)
	}
	iss := r.signIn(t)
	r.now = r.now.Add(time.Hour + time.Second)
	if _, err := r.svc.Authenticate(context.Background(), iss.Token); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("expired session accepted: %v", err)
	}
	for _, bad := range []string{"", "Bearer x", "exs_doesnotexist", "exs_" + strings.Repeat("a", 200)} {
		if _, err := r.svc.Authenticate(context.Background(), bad); !errors.Is(err, auth.ErrSessionInvalid) {
			t.Fatalf("bad token %q accepted: %v", bad, err)
		}
	}
}

func TestOutstandingNonceCap(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 5; i++ {
		if _, err := r.svc.Challenge(context.Background(), r.addr); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.svc.Challenge(context.Background(), r.addr); !errors.Is(err, auth.ErrTooManyNonces) {
		t.Fatalf("expected cap, got %v", err)
	}
	r.now = r.now.Add(6 * time.Minute) // all expired
	if _, err := r.svc.Challenge(context.Background(), r.addr); err != nil {
		t.Fatalf("cap should reset after expiry: %v", err)
	}
}

func TestConcurrentVerifyOfOneNonceIssuesOneSession(t *testing.T) {
	r := newRig(t)
	ch, _ := r.svc.Challenge(context.Background(), r.addr)
	sig := r.sign(ch.Message, r.priv)
	var ok, rejected atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.svc.Verify(context.Background(), r.addr, ch.Nonce, sig); err == nil {
				ok.Add(1)
			} else if errors.Is(err, auth.ErrNonceInvalid) {
				rejected.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || rejected.Load() != 19 {
		t.Fatalf("concurrent verify: %d succeeded, %d rejected", ok.Load(), rejected.Load())
	}
}

func TestSessionsSurviveRestart(t *testing.T) {
	path := t.TempDir() + "/auth.db"
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(nil)
	addr := solana.EncodeBase58(pub)
	svc := auth.NewService(st, auth.Config{Domain: "d", URI: "https://d"}, nil)
	ch, _ := svc.Challenge(context.Background(), addr)
	iss, err := svc.Verify(context.Background(), addr, ch.Nonce, solana.EncodeBase58(ed25519.Sign(priv, []byte(ch.Message))))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	st2, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if sess, err := auth.NewService(st2, auth.Config{Domain: "d", URI: "https://d"}, nil).Authenticate(context.Background(), iss.Token); err != nil || sess.Wallet != addr {
		t.Fatalf("session lost on restart: %v", err)
	}
}
