package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/auth"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type authHarness struct {
	srv   *Server
	store *store.Store
	now   time.Time
	chain *fakeChain
}

type user struct {
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	addr  string
	token string
}

func newUser() *user {
	pub, priv, _ := ed25519.GenerateKey(nil)
	return &user{pub: pub, priv: priv, addr: solana.EncodeBase58(pub)}
}

func newAuthHarness(t *testing.T) *authHarness {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &authHarness{store: st, now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC), chain: &fakeChain{}}
	clock := func() time.Time { return h.now }
	h.srv = New(Options{
		Store: st, Swap: &signingSwap{}, Chain: h.chain, Notifier: &recNotifier{},
		Auth:              auth.NewService(st, auth.Config{Domain: "exit.example", URI: "https://exit.example"}, clock),
		AuthRatePerMinute: 6, AuthBurst: 6,
		DefaultExitMint: sol, DefaultSlippageBps: 300, DemoEnabled: true,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: clock,
	})
	return h
}

func (h *authHarness) call(t *testing.T, method, path, token string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

// signIn runs the full SIWS flow over HTTP.
func (h *authHarness) signIn(t *testing.T, u *user) {
	t.Helper()
	rec, ch := h.call(t, "POST", "/v1/auth/challenge", "", map[string]any{"wallet": u.addr})
	if rec.Code != 200 {
		t.Fatalf("challenge = %d %v", rec.Code, ch)
	}
	sig := solana.EncodeBase58(ed25519.Sign(u.priv, []byte(ch["message"].(string))))
	rec, out := h.call(t, "POST", "/v1/auth/verify", "", map[string]any{"wallet": u.addr, "nonce": ch["nonce"], "signature": sig})
	if rec.Code != 200 || out["wallet"] != u.addr {
		t.Fatalf("verify = %d %v", rec.Code, out)
	}
	u.token = out["token"].(string)
}

func TestProtectedRoutesRequireSession(t *testing.T) {
	h := newAuthHarness(t)
	u := newUser()
	routes := []struct {
		method, path string
		body         any
	}{
		{"POST", "/v1/device", map[string]any{"pushToken": "t", "platform": "android"}},
		{"DELETE", "/v1/device", map[string]any{"pushToken": "t"}},
		{"GET", "/v1/wallet/" + u.addr + "/holdings", nil},
		{"GET", "/v1/wallet/" + u.addr + "/watches", nil},
		{"GET", "/v1/wallet/" + u.addr + "/alerts", nil},
		{"POST", "/v1/watch", map[string]any{"mint": mint}},
		{"DELETE", "/v1/watch/1", nil},
		{"POST", "/v1/sell/quote", map[string]any{"inputMint": mint, "amount": "1"}},
		{"POST", "/v1/sell/transaction", map[string]any{"quoteId": "x"}},
		{"POST", "/v1/sell/submit", map[string]any{"quoteId": "x", "signedTransactionBase64": "AAAA"}},
		{"POST", "/v1/demo/start", map[string]any{}},
		{"GET", "/v1/auth/session", nil},
		// deprecated aliases are protected too
		{"POST", "/v1/devices", map[string]any{"pushToken": "t", "platform": "android"}},
		{"GET", "/v1/wallets/" + u.addr + "/watchlist", nil},
		{"POST", "/v1/exit/quote", map[string]any{"inputMint": mint, "amount": "1"}},
	}
	for _, rt := range routes {
		for _, tok := range []string{"", "exs_forged", "garbage"} {
			rec, out := h.call(t, rt.method, rt.path, tok, rt.body)
			if rec.Code != http.StatusUnauthorized || errCode(out) != CodeUnauthorized {
				t.Errorf("%s %s token=%q: got %d %v", rt.method, rt.path, tok, rec.Code, out)
			}
		}
	}
	// Public routes stay public.
	if rec, out := h.call(t, "GET", "/healthz", "", nil); rec.Code != 200 || out["auth"] != true {
		t.Fatalf("healthz = %d %v", rec.Code, out)
	}
	if rec, _ := h.call(t, "GET", "/v1/token/"+mint, "", nil); rec.Code != 200 {
		t.Fatalf("token detail should be public, got %d", rec.Code)
	}
}

func TestSessionDerivesWalletAndEnforcesOwnership(t *testing.T) {
	h := newAuthHarness(t)
	alice, bob := newUser(), newUser()
	h.signIn(t, alice)
	h.signIn(t, bob)

	// Wallet comes from the session even when the body omits it.
	rec, dev := h.call(t, "POST", "/v1/device", alice.token, map[string]any{"fcmToken": "alice-phone"})
	if rec.Code != 204 {
		t.Fatalf("device = %d %v", rec.Code, dev)
	}
	if devs, _ := h.store.DevicesForWallet(context.Background(), alice.addr); len(devs) != 1 || devs[0].PushToken != "alice-phone" {
		t.Fatalf("device not bound to the session wallet: %v", devs)
	}
	// Claiming another wallet is forbidden (path, body, query).
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/v1/wallet/" + bob.addr + "/watches", nil},
		{"GET", "/v1/wallet/" + bob.addr + "/holdings", nil},
		{"GET", "/v1/wallet/" + bob.addr + "/alerts", nil},
		{"POST", "/v1/watch", map[string]any{"wallet": bob.addr, "mint": mint}},
		{"POST", "/v1/device", map[string]any{"wallet": bob.addr, "pushToken": "x", "platform": "android"}},
		{"POST", "/v1/sell/quote", map[string]any{"wallet": bob.addr, "inputMint": mint, "amount": "1"}},
		{"DELETE", "/v1/watch/1?wallet=" + bob.addr, nil},
	} {
		if rec, out := h.call(t, c.method, c.path, alice.token, c.body); rec.Code != http.StatusForbidden || errCode(out) != CodeForbidden {
			t.Errorf("%s %s as alice: got %d %v", c.method, c.path, rec.Code, out)
		}
	}

	// Bob's watch cannot be deleted by Alice even by id.
	_, w := h.call(t, "POST", "/v1/watch", bob.token, map[string]any{"mint": mint})
	id := int64(w["id"].(float64))
	if rec, _ := h.call(t, "DELETE", "/v1/watch/"+itoa64(id), alice.token, nil); rec.Code != 404 {
		t.Fatalf("alice deleted bob's watch: %d", rec.Code)
	}
	if rec, _ := h.call(t, "DELETE", "/v1/watch/"+itoa64(id), bob.token, nil); rec.Code != 204 {
		t.Fatalf("bob delete own watch: %d", rec.Code)
	}

	// Private watch status on public token detail: only for the session wallet.
	h.call(t, "POST", "/v1/watch", bob.token, map[string]any{"mint": mint})
	if _, out := h.call(t, "GET", "/v1/token/"+mint+"?wallet="+bob.addr, "", nil); out["watch"] != nil {
		t.Fatal("anonymous caller learned bob's watch via ?wallet=")
	}
	if _, out := h.call(t, "GET", "/v1/token/"+mint+"?wallet="+bob.addr, alice.token, nil); out["watch"] != nil {
		t.Fatal("alice learned bob's watch via ?wallet=")
	}
	if _, out := h.call(t, "GET", "/v1/token/"+mint, bob.token, nil); out["watch"] == nil {
		t.Fatal("bob should see his own watch")
	}

	// Devices: Alice cannot unregister Bob's token.
	h.call(t, "POST", "/v1/device", bob.token, map[string]any{"pushToken": "bob-phone", "platform": "android"})
	h.call(t, "DELETE", "/v1/device", alice.token, map[string]any{"pushToken": "bob-phone"})
	if devs, _ := h.store.DevicesForMint(context.Background(), mint); len(devs) != 1 || devs[0].PushToken != "bob-phone" {
		t.Fatalf("bob's device after alice's delete: %+v", devs)
	}
}

func TestSellStatusIsPrivateToOwner(t *testing.T) {
	h := newAuthHarness(t)
	alice, bob := newUser(), newUser()
	h.signIn(t, alice)
	h.signIn(t, bob)
	sig := solana.EncodeBase58(bytes.Repeat([]byte{7}, 64))
	h.store.CreateSell(context.Background(), domain.Sell{Signature: sig, Wallet: alice.addr, QuoteID: "q", InputMint: mint,
		OutputMint: sol, InAmount: "1", OutAmount: "1", Status: domain.SellSubmitted})
	if rec, _ := h.call(t, "GET", "/v1/sell/"+sig, bob.token, nil); rec.Code != 404 {
		t.Fatalf("bob saw alice's sell: %d", rec.Code)
	}
	if rec, _ := h.call(t, "GET", "/v1/sell/"+sig, "", nil); rec.Code != 401 {
		t.Fatalf("anonymous sell status: %d", rec.Code)
	}
	if rec, out := h.call(t, "GET", "/v1/sell/"+sig, alice.token, nil); rec.Code != 200 || out["wallet"] != alice.addr {
		t.Fatalf("alice own sell: %d %v", rec.Code, out)
	}
}

func TestHTTPReplayWrongSignerAndLogout(t *testing.T) {
	h := newAuthHarness(t)
	u, mallory := newUser(), newUser()
	_, ch := h.call(t, "POST", "/v1/auth/challenge", "", map[string]any{"wallet": u.addr})
	good := solana.EncodeBase58(ed25519.Sign(u.priv, []byte(ch["message"].(string))))
	bad := solana.EncodeBase58(ed25519.Sign(mallory.priv, []byte(ch["message"].(string))))

	if rec, out := h.call(t, "POST", "/v1/auth/verify", "", map[string]any{"wallet": u.addr, "nonce": ch["nonce"], "signature": bad}); rec.Code != 401 || errCode(out) != CodeUnauthorized {
		t.Fatalf("wrong signer: %d %v", rec.Code, out)
	}
	rec, out := h.call(t, "POST", "/v1/auth/verify", "", map[string]any{"wallet": u.addr, "nonce": ch["nonce"], "signature": good})
	if rec.Code != 200 {
		t.Fatalf("verify: %d %v", rec.Code, out)
	}
	token := out["token"].(string)
	if rec, _ := h.call(t, "POST", "/v1/auth/verify", "", map[string]any{"wallet": u.addr, "nonce": ch["nonce"], "signature": good}); rec.Code != 401 {
		t.Fatalf("replay accepted: %d", rec.Code)
	}
	if rec, out := h.call(t, "GET", "/v1/auth/session", token, nil); rec.Code != 200 || out["wallet"] != u.addr {
		t.Fatalf("session: %d %v", rec.Code, out)
	}
	if rec, _ := h.call(t, "POST", "/v1/auth/logout", token, nil); rec.Code != 204 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec, _ := h.call(t, "GET", "/v1/wallet/"+u.addr+"/watches", token, nil); rec.Code != 401 {
		t.Fatalf("revoked token still works: %d", rec.Code)
	}
	// Expired session.
	h.signIn(t, u)
	h.now = h.now.Add(13 * time.Hour)
	if rec, _ := h.call(t, "GET", "/v1/wallet/"+u.addr+"/watches", u.token, nil); rec.Code != 401 {
		t.Fatalf("expired session works: %d", rec.Code)
	}
	// Unknown fields (e.g. a client trying to supply the message) are rejected.
	if rec, _ := h.call(t, "POST", "/v1/auth/verify", "", map[string]any{"wallet": u.addr, "nonce": "n", "signature": good, "message": "x"}); rec.Code != 400 {
		t.Fatalf("client-supplied message field accepted: %d", rec.Code)
	}
}

func TestAuthEndpointsAreRateLimited(t *testing.T) {
	h := newAuthHarness(t) // burst 6, 6/min
	var last *httptest.ResponseRecorder
	for i := 0; i < 7; i++ {
		last, _ = h.call(t, "POST", "/v1/auth/challenge", "", map[string]any{"wallet": newUser().addr})
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" {
		t.Fatalf("7th request: %d retry-after=%q", last.Code, last.Header().Get("Retry-After"))
	}
	h.now = h.now.Add(11 * time.Second) // refill one token at 6/min
	if rec, _ := h.call(t, "POST", "/v1/auth/challenge", "", map[string]any{"wallet": newUser().addr}); rec.Code != 200 {
		t.Fatalf("after refill: %d", rec.Code)
	}
	// X-Forwarded-For is NOT trusted by default (cannot be used to dodge the limit).
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("POST", "/v1/auth/challenge", strings.NewReader(`{"wallet":"`+newUser().addr+`"}`))
		req.Header.Set("X-Forwarded-For", "10.0.0."+itoa64(int64(i)))
		rec := httptest.NewRecorder()
		h.srv.ServeHTTP(rec, req)
		if i > 0 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("spoofed XFF bypassed the limiter: %d", rec.Code)
		}
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
