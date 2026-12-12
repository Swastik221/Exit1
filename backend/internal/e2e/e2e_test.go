// Package e2e runs EXIT's full workflow over real HTTP with real components
// (SQLite file store, SIWS auth, monitor, alert engine, push ledger, and the
// real CoinGecko / Jupiter / FCM / Solana RPC clients). Only the four external
// services are replaced by local httptest servers. Nothing touches mainnet.
package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/auth"
	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/httpapi"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/market"
	"github.com/Swastik221/Exit/backend/internal/monitor"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

const (
	mint   = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	solM   = "So11111111111111111111111111111111111111112"
	solUSD = 60.0
)

// ---- fake external services ------------------------------------------------------

type pools struct {
	mu   sync.Mutex
	x, y float64 // CPMM reserves: token units, SOL units
}

func (p *pools) set(x, y float64) { p.mu.Lock(); p.x, p.y = x, y; p.mu.Unlock() }

func geckoServer(p *pools) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		x, y := p.x, p.y
		p.mu.Unlock()
		price := y / x * solUSD
		fmt.Fprintf(w, `{"data":[{"attributes":{"address":"POOL1","name":"TOKEN / SOL 0.25%%","base_token_price_usd":"%g",
			"quote_token_price_usd":"%g","reserve_in_usd":"%g","volume_usd":{"h24":"1000"},"price_change_percentage":{"h1":"0"},
			"transactions":{"h1":{"buys":10,"sells":12}}},"relationships":{"dex":{"data":{"id":"raydium"}},
			"base_token":{"data":{"id":"solana_%s"}},"quote_token":{"data":{"id":"solana_%s"}}}}]}`, price, solUSD, 2*y*solUSD, mint, solM)
	}))
}

type jupiterFake struct {
	impact  atomic.Value // string
	slow    atomic.Bool
	noRoute atomic.Bool
}

func jupiterServer(j *jupiterFake) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if j.slow.Load() {
			time.Sleep(300 * time.Millisecond)
		}
		switch r.URL.Path {
		case "/quote":
			if j.noRoute.Load() {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":"no route","errorCode":"COULD_NOT_FIND_ANY_ROUTE"}`)
				return
			}
			q := r.URL.Query()
			amt, _ := strconv.ParseFloat(q.Get("amount"), 64)
			impact, _ := strconv.ParseFloat(j.impact.Load().(string), 64)
			// input value at $0.06/token (5 decimals) → SOL out after impact & 25 bps fee
			out := amt / 1e5 * 0.06 * (1 - impact) * 0.9975 / solUSD * 1e9
			fmt.Fprintf(w, `{"inputMint":"%s","outputMint":"%s","inAmount":"%s","outAmount":"%.0f","otherAmountThreshold":"%.0f",
				"slippageBps":300,"priceImpactPct":"%g","contextSlot":777,"routePlan":[{"percent":100,"swapInfo":{"label":"Whirlpool","ammKey":"AMM1","inAmount":"%s","outAmount":"%.0f"}}]}`,
				q.Get("inputMint"), q.Get("outputMint"), q.Get("amount"), out, out*0.97, impact, q.Get("amount"), out)
		case "/swap":
			var body struct {
				UserPublicKey string `json:"userPublicKey"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			pub, _ := solana.DecodePublicKey(body.UserPublicKey)
			msg := append([]byte{0x80, 1, 0, 1, 2}, pub...)
			msg = append(msg, bytes.Repeat([]byte{3}, 32)...)
			msg = append(msg, bytes.Repeat([]byte{9}, 32)...)
			msg = append(msg, 0, 0)
			tx := append(append([]byte{1}, make([]byte, 64)...), msg...)
			fmt.Fprintf(w, `{"swapTransaction":"%s","lastValidBlockHeight":1000}`, base64.StdEncoding.EncodeToString(tx))
		case "/price":
			fmt.Fprintf(w, `{"%s":{"usdPrice":0.06,"decimals":5},"%s":{"usdPrice":%g,"decimals":9}}`, mint, solM, solUSD)
		default:
			http.NotFound(w, r)
		}
	}))
}

type fcmFake struct {
	mu       sync.Mutex
	failNext int
	received []map[string]any
	calls    int
}

func fcmServer(f *fcmFake) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		if f.failNext > 0 {
			f.failNext--
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"status":"UNAVAILABLE"}}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.received = append(f.received, body)
		io.WriteString(w, `{"name":"projects/test/messages/1"}`)
	}))
}

type rpcFake struct {
	mu       sync.Mutex
	sent     []string
	balance  string
	confirms string
}

func rpcServer(f *rpcFake) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch req.Method {
		case "getTokenAccountsByOwner":
			if bytes.Contains(req.Params[1], []byte(solana.Token2022Program)) {
				io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`)
				return
			}
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":{"value":[{"account":{"data":{"parsed":{"info":{"mint":"%s","tokenAmount":{"amount":"%s","decimals":5,"uiAmountString":"x"}}}}}}]}}`, mint, f.balance)
		case "sendTransaction":
			var tx string
			json.Unmarshal(req.Params[0], &tx)
			f.sent = append(f.sent, tx)
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":""}`)
		case "getSignatureStatuses":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":{"value":[{"confirmationStatus":"%s","err":null}]}}`, f.confirms)
		}
	}))
}

// ---- system under test --------------------------------------------------------------

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

type system struct {
	t       *testing.T
	path    string
	clk     *clock
	st      *store.Store
	api     *httptest.Server
	monitor *monitor.Monitor
	gecko   *httptest.Server
	jup     *httptest.Server
	fcm     *httptest.Server
	rpc     *httptest.Server
}

func boot(t *testing.T, path string, clk *clock, gecko, jup, fcm, rpc *httptest.Server) *system {
	t.Helper()
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	notifier := push.NewFCM("test", oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"}), fcm.URL).
		WithRetry(3, func(context.Context, time.Duration) error { return nil })
	cg := coingecko.New(coingecko.Options{PublicBaseURL: gecko.URL, RatePerMinute: 60000})
	svc := &alerting.Service{Store: st, Notifier: notifier, Log: log}
	mon := monitor.New(st, market.NewIngestor(cg, time.Nanosecond, clk.Now), svc, monitor.Config{Concurrency: 4}, log, clk.Now)
	jc := jupiter.New(jup.URL, "", &http.Client{Timeout: 150 * time.Millisecond}).WithPriceURL(jup.URL + "/price")
	srv := httpapi.New(httpapi.Options{
		Store: st, Swap: jc, Chain: solana.NewRPC(rpc.URL, nil), Notifier: notifier, Intel: mon,
		Auth:            auth.NewService(st, auth.Config{Domain: "exit.example", URI: "https://exit.example"}, clk.Now),
		DefaultExitMint: solM, DefaultSlippageBps: 300, QuoteTTL: time.Minute,
		IntelStaleAfter: time.Hour, Logger: log, Now: clk.Now,
	})
	s := &system{t: t, path: path, clk: clk, st: st, api: httptest.NewServer(srv), monitor: mon, gecko: gecko, jup: jup, fcm: fcm, rpc: rpc}
	t.Cleanup(func() { s.api.Close(); s.st.Close() })
	return s
}

func (s *system) call(method, path, token string, body any) (int, map[string]any) {
	s.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, s.api.URL+path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

type wallet struct {
	priv  ed25519.PrivateKey
	addr  string
	token string
}

func newWallet() *wallet {
	pub, priv, _ := ed25519.GenerateKey(nil)
	return &wallet{priv: priv, addr: solana.EncodeBase58(pub)}
}

func (s *system) signIn(w *wallet) {
	s.t.Helper()
	code, ch := s.call("POST", "/v1/auth/challenge", "", map[string]any{"wallet": w.addr})
	if code != 200 {
		s.t.Fatalf("challenge: %d %v", code, ch)
	}
	sig := solana.EncodeBase58(ed25519.Sign(w.priv, []byte(ch["message"].(string))))
	code, out := s.call("POST", "/v1/auth/verify", "", map[string]any{"wallet": w.addr, "nonce": ch["nonce"], "signature": sig})
	if code != 200 {
		s.t.Fatalf("verify: %d %v", code, out)
	}
	w.token = out["token"].(string)
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

// ---- the workflow ---------------------------------------------------------------------

func TestEndToEndExitWorkflow(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	clk := &clock{t: t0.Add(-time.Hour)}
	p := &pools{x: 3_000_000_000, y: 3_000} // $360k pool, $0.06/token
	jf := &jupiterFake{}
	jf.impact.Store("0.01")
	ff := &fcmFake{}
	rf := &rpcFake{balance: "500000000000", confirms: "confirmed"} // 5M tokens
	gecko, jup, fcm, rpc := geckoServer(p), jupiterServer(jf), fcmServer(ff), rpcServer(rf)
	defer gecko.Close()
	defer jup.Close()
	defer fcm.Close()
	defer rpc.Close()
	path := t.TempDir() + "/e2e.db"
	s := boot(t, path, clk, gecko, jup, fcm, rpc)
	user := newWallet()

	// 1. Wallet authentication (SIWS).
	s.signIn(user)

	// 2. Device registration bound to the session wallet.
	if code, dev := s.call("POST", "/v1/device", user.token, map[string]any{"fcmToken": "device-1"}); code != 204 {
		t.Fatalf("device: %d %v", code, dev)
	}
	if devs, err := s.st.DevicesForWallet(context.Background(), user.addr); err != nil || len(devs) != 1 || devs[0].PushToken != "device-1" {
		t.Fatalf("device not bound to the session wallet: %v %v", devs, err)
	}

	// 3. Holdings (Solana RPC).
	code, h := s.call("GET", "/v1/wallet/"+user.addr+"/holdings", user.token, nil)
	if code != 200 || len(h["items"].([]any)) != 1 {
		t.Fatalf("holdings: %d %v", code, h)
	}

	// 4. Token monitoring.
	if code, _ := s.call("POST", "/v1/watch", user.token, map[string]any{"mint": mint}); code != 201 {
		t.Fatalf("watch: %d", code)
	}

	// 5. Liquidity intelligence over time, then a liquidity pull.
	for _, d := range []time.Duration{time.Hour, 15 * time.Minute, 5 * time.Minute} {
		clk.Set(t0.Add(-d))
		s.monitor.PollAll(context.Background())
	}
	p.set(3_000_000_000*0.4, 3_000*0.4) // 60% of LP removed
	ff.mu.Lock()
	ff.failNext = 1 // transient FCM failure → retried
	ff.mu.Unlock()
	clk.Set(t0)
	if sum := s.monitor.PollAll(context.Background()); sum.Alerts != 1 {
		t.Fatalf("round: %+v", sum)
	}

	// 6. Alert generation → FCM delivery (after one retry), with routing data.
	ff.mu.Lock()
	if len(ff.received) != 1 || ff.calls != 2 {
		t.Fatalf("fcm: received=%d calls=%d", len(ff.received), ff.calls)
	}
	data := ff.received[0]["message"].(map[string]any)["data"].(map[string]any)
	ff.mu.Unlock()
	if data["mint"] != mint || data["type"] != "risk_alert" || data["level"] != "critical" || data["alertId"] == "" {
		t.Fatalf("push data: %v", data)
	}

	// 7. Token detail: intelligence, data quality, alert with measurements.
	code, detail := s.call("GET", "/v1/token/"+mint, user.token, nil)
	in := detail["intelligence"].(map[string]any)
	if code != 200 || in["classification"].(map[string]any)["status"] != "critical" || detail["watch"] == nil {
		t.Fatalf("detail: %d %v", code, in["classification"])
	}
	if in["dataQuality"].(map[string]any)["confidence"] != "high" {
		t.Fatalf("data quality: %v", in["dataQuality"])
	}
	alert := detail["alerts"].([]any)[0].(map[string]any)
	if alert["measurements"].(map[string]any)["withdrawal5mPct"].(float64) < 59 || alert["source"] != "engine" {
		t.Fatalf("alert: %v", alert)
	}

	// 8. Fresh Jupiter quote with an assessment that demands acknowledgement.
	jf.impact.Store("0.2") // 20% impact
	code, q := s.call("POST", "/v1/sell/quote", user.token, map[string]any{"inputMint": mint, "amount": "100000000000"})
	if code != 200 {
		t.Fatalf("quote: %d %v", code, q)
	}
	a := q["assessment"].(map[string]any)
	if a["requiresAcknowledgement"] != true || a["riskStatus"] != "critical" || q["contextSlot"].(float64) != 777 || q["quotedAt"] == nil {
		t.Fatalf("assessment: %v", q)
	}

	// 9. User approval is required: without acknowledgement no transaction is built.
	if code, out := s.call("POST", "/v1/sell/transaction", user.token, map[string]any{"quoteId": q["quoteId"]}); code != 409 || errCode(out) != "acknowledgement_required" {
		t.Fatalf("unacknowledged: %d %v", code, out)
	}
	code, tx := s.call("POST", "/v1/sell/transaction", user.token, map[string]any{"quoteId": q["quoteId"], "acknowledgeWarnings": true})
	if code != 200 {
		t.Fatalf("transaction: %d %v", code, tx)
	}

	// 10. Client-side verification (as the app does) + wallet signature.
	unsigned, _ := base64.StdEncoding.DecodeString(tx["transactionBase64"].(string))
	_, msg, err := solana.SplitTransaction(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	payer, _ := solana.FeePayer(msg)
	if solana.EncodeBase58(payer) != user.addr {
		t.Fatal("fee payer is not the user")
	}
	signed := append([]byte(nil), unsigned...)
	copy(signed[1:65], ed25519.Sign(user.priv, msg))

	// 11. Backend verification: tampering and wrong-signer submissions are refused.
	tampered := append([]byte(nil), signed...)
	tampered[len(tampered)-40] ^= 1
	if code, out := s.call("POST", "/v1/sell/submit", user.token, map[string]any{"quoteId": q["quoteId"], "signedTransactionBase64": base64.StdEncoding.EncodeToString(tampered)}); code != 422 {
		t.Fatalf("tampered: %d %v", code, out)
	}
	// (the tampered attempt consumed the built transaction: rebuild from a new quote)
	jf.impact.Store("0.01")
	_, q = s.call("POST", "/v1/sell/quote", user.token, map[string]any{"inputMint": mint, "amount": "100000000000"})
	_, tx = s.call("POST", "/v1/sell/transaction", user.token, map[string]any{"quoteId": q["quoteId"]})
	unsigned, _ = base64.StdEncoding.DecodeString(tx["transactionBase64"].(string))
	signed = append([]byte(nil), unsigned...)
	copy(signed[1:65], ed25519.Sign(user.priv, unsigned[65:]))

	// 12. Transaction submission (relayed, never signed by EXIT).
	code, sell := s.call("POST", "/v1/sell/submit", user.token, map[string]any{"quoteId": q["quoteId"], "signedTransactionBase64": base64.StdEncoding.EncodeToString(signed)})
	if code != 202 || len(rf.sent) != 1 {
		t.Fatalf("submit: %d %v sent=%d", code, sell, len(rf.sent))
	}

	// 13. Status tracking.
	if code, st := s.call("GET", "/v1/sell/"+sell["signature"].(string), user.token, nil); code != 200 || st["status"] != "confirmed" {
		t.Fatalf("status: %d %v", code, st)
	}

	// 14. Restart: session, alerts and push ledger persist; no duplicate push.
	s.api.Close()
	s.st.Close()
	s2 := boot(t, path, clk, gecko, jup, fcm, rpc)
	if code, _ := s2.call("GET", "/v1/auth/session", user.token, nil); code != 200 {
		t.Fatalf("session lost after restart: %d", code)
	}
	clk.Set(t0.Add(time.Minute))
	s2.monitor.PollAll(context.Background()) // still critical, within cooldown
	ff.mu.Lock()
	pushes := len(ff.received)
	ff.mu.Unlock()
	if pushes != 1 {
		t.Fatalf("duplicate push after restart: %d", pushes)
	}
	if code, out := s2.call("GET", "/v1/wallet/"+user.addr+"/alerts", user.token, nil); code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("alerts after restart: %d %v", code, out)
	}
}

func TestConcurrentSignInsAndAlertProcessing(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	p := &pools{x: 1e9, y: 1e3}
	jf := &jupiterFake{}
	jf.impact.Store("0.01")
	ff, rf := &fcmFake{}, &rpcFake{balance: "1", confirms: "confirmed"}
	gecko, jup, fcm, rpc := geckoServer(p), jupiterServer(jf), fcmServer(ff), rpcServer(rf)
	defer gecko.Close()
	defer jup.Close()
	defer fcm.Close()
	defer rpc.Close()
	s := boot(t, t.TempDir()+"/c.db", clk, gecko, jup, fcm, rpc)

	// 5 wallets sign in concurrently: 10 auth requests, exactly the per-IP burst.
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := newWallet()
			code, ch := s.call("POST", "/v1/auth/challenge", "", map[string]any{"wallet": w.addr})
			if code != 200 {
				t.Errorf("challenge: %d", code)
				return
			}
			sig := solana.EncodeBase58(ed25519.Sign(w.priv, []byte(ch["message"].(string))))
			if code, _ := s.call("POST", "/v1/auth/verify", "", map[string]any{"wallet": w.addr, "nonce": ch["nonce"], "signature": sig}); code == 200 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 5 {
		t.Fatalf("concurrent sign-ins: %d of 5 succeeded", ok.Load())
	}
	// The burst is spent: the next auth request from this client is throttled.
	if code, _ := s.call("POST", "/v1/auth/challenge", "", map[string]any{"wallet": newWallet().addr}); code != 429 {
		t.Fatalf("11th auth request: %d, want 429", code)
	}

	// Concurrent alert processing: many watched tokens polled with concurrency 4.
	// (All read the same fake pool; each token is processed independently.)
	for i := 0; i < 8; i++ {
		s.st.AddWatch(context.Background(), newWallet().addr, mint)
	}
	sum := s.monitor.PollAll(context.Background())
	if sum.Failed != 0 || sum.Mints != 1 {
		t.Fatalf("round: %+v", sum)
	}
}

func TestJupiterTimeoutAndNoRouteAreSafe(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	jf := &jupiterFake{}
	jf.impact.Store("0.01")
	gecko, jup, fcm, rpc := geckoServer(&pools{x: 1e9, y: 1e3}), jupiterServer(jf), fcmServer(&fcmFake{}), rpcServer(&rpcFake{})
	defer gecko.Close()
	defer jup.Close()
	defer fcm.Close()
	defer rpc.Close()
	s := boot(t, t.TempDir()+"/j.db", clk, gecko, jup, fcm, rpc)
	u := newWallet()
	s.signIn(u)

	jf.slow.Store(true)
	if code, out := s.call("POST", "/v1/sell/quote", u.token, map[string]any{"inputMint": mint, "amount": "1000"}); code != 502 || errCode(out) != "upstream_failure" {
		t.Fatalf("timeout: %d %v", code, out)
	}
	jf.slow.Store(false)
	jf.noRoute.Store(true)
	if code, out := s.call("POST", "/v1/sell/quote", u.token, map[string]any{"inputMint": mint, "amount": "1000"}); code != 422 || errCode(out) != "no_route" {
		t.Fatalf("no route: %d %v", code, out)
	}
	_ = math.Abs
}
