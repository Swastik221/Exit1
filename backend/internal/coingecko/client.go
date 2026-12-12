// Package coingecko is the external API client for CoinGecko on-chain pool
// data. It only fetches and decodes; domain interpretation (which side of a
// pool is the watched token, liquidity math) lives in internal/market.
//
// Two modes, same JSON:API response shape:
//   - pro:    CoinGecko Analyst API, https://pro-api.coingecko.com/api/v3/onchain/...
//     with the x-cg-pro-api-key header (server-side only).
//   - public: CoinGecko's free GeckoTerminal API, https://api.geckoterminal.com/api/v2/...
//     no key, ~30 calls/min. Used automatically when no key is configured.
package coingecko

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const network = "solana"

type Mode string

const (
	ModePro    Mode = "coingecko_pro"
	ModePublic Mode = "geckoterminal_public"
)

type Options struct {
	ProBaseURL    string // default https://pro-api.coingecko.com/api/v3
	PublicBaseURL string // default https://api.geckoterminal.com/api/v2
	APIKey        string // empty => public mode
	RatePerMinute int    // client-side limit; default 25 public / 250 pro
	MaxRetries    int    // default 3
	HTTP          *http.Client
	Sleep         func(ctx context.Context, d time.Duration) error // injectable for tests
}

type Client struct {
	mode       Mode
	baseURL    string
	pathPrefix string
	apiKey     string
	http       *http.Client
	maxRetries int
	limiter    *limiter
	sleep      func(ctx context.Context, d time.Duration) error
}

func New(o Options) *Client {
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if o.MaxRetries <= 0 {
		o.MaxRetries = 3
	}
	if o.Sleep == nil {
		o.Sleep = sleepCtx
	}
	c := &Client{apiKey: o.APIKey, http: o.HTTP, maxRetries: o.MaxRetries, sleep: o.Sleep}
	if o.APIKey != "" {
		c.mode, c.baseURL, c.pathPrefix = ModePro, firstNonEmpty(o.ProBaseURL, "https://pro-api.coingecko.com/api/v3"), "/onchain"
		if o.RatePerMinute <= 0 {
			o.RatePerMinute = 250
		}
	} else {
		c.mode, c.baseURL = ModePublic, firstNonEmpty(o.PublicBaseURL, "https://api.geckoterminal.com/api/v2")
		if o.RatePerMinute <= 0 {
			// Documented as ~30/min, but in practice the free API returned 429
			// after ~6 calls in under a minute (M3 live test). Stay well below.
			o.RatePerMinute = 10
		}
	}
	c.baseURL = strings.TrimRight(c.baseURL, "/")
	c.limiter = newLimiter(o.RatePerMinute)
	return c
}

func (c *Client) Mode() Mode { return c.mode }

// RatePerMinute is the client-side request budget.
func (c *Client) RatePerMinute() int { return int(time.Minute / c.limiter.interval) }

// Configured reports whether market data is available (always true: public mode needs no key).
func (c *Client) Configured() bool { return true }

// TxnCounts are buy/sell transaction counts in a window.
type TxnCounts struct {
	Buys  int
	Sells int
}

// Pool is one liquidity pool as reported by CoinGecko. Prices are USD.
// BasePriceUSD/QuotePriceUSD refer to the pool's base and quote tokens.
type Pool struct {
	Address       string
	Name          string
	DEX           string
	BaseMint      string
	QuoteMint     string
	BasePriceUSD  float64
	QuotePriceUSD float64
	ReserveUSD    float64
	VolumeUSD24h  float64
	Txns          map[string]TxnCounts // keys: m5, m15, m30, h1, h6, h24
	PriceChange   map[string]float64   // % change of the BASE token price; keys: m5, h1, h6, h24
	FeeBps        int                  // parsed from the pool name ("Bonk / SOL 0.25%"), 0 if unknown
	PoolCreatedAt time.Time

	// Phase 1 compatibility fields (base-token view).
	PriceUSD      float64
	Buys1h        int
	Sells1h       int
	PriceChange1h float64
}

var ErrRateLimited = errors.New("coingecko: rate limited")

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("coingecko: HTTP %d: %s", e.Status, e.Body) }

var feeInName = regexp.MustCompile(`(\d+(?:\.\d+)?)%\s*$`)

// TokenPools returns the top pools (first page, up to 20, ordered by liquidity) for a Solana mint.
func (c *Client) TokenPools(ctx context.Context, mint string) ([]Pool, error) {
	path := fmt.Sprintf("%s/networks/%s/tokens/%s/pools?page=1", c.pathPrefix, network, url.PathEscape(mint))
	var resp struct {
		Data []struct {
			Attributes struct {
				Address               string            `json:"address"`
				Name                  string            `json:"name"`
				BaseTokenPriceUSD     string            `json:"base_token_price_usd"`
				QuoteTokenPriceUSD    string            `json:"quote_token_price_usd"`
				ReserveInUSD          string            `json:"reserve_in_usd"`
				PoolCreatedAt         string            `json:"pool_created_at"`
				VolumeUSD             map[string]string `json:"volume_usd"`
				PriceChangePercentage map[string]string `json:"price_change_percentage"`
				Transactions          map[string]struct {
					Buys  int `json:"buys"`
					Sells int `json:"sells"`
				} `json:"transactions"`
			} `json:"attributes"`
			Relationships struct {
				DEX        relationship `json:"dex"`
				BaseToken  relationship `json:"base_token"`
				QuoteToken relationship `json:"quote_token"`
			} `json:"relationships"`
		} `json:"data"`
	}
	if err := c.get(ctx, path, &resp); err != nil {
		return nil, err
	}
	pools := make([]Pool, 0, len(resp.Data))
	for _, d := range resp.Data {
		a := d.Attributes
		created, _ := time.Parse(time.RFC3339, a.PoolCreatedAt)
		p := Pool{
			Address:       a.Address,
			Name:          a.Name,
			DEX:           d.Relationships.DEX.Data.ID,
			BaseMint:      stripNetwork(d.Relationships.BaseToken.Data.ID),
			QuoteMint:     stripNetwork(d.Relationships.QuoteToken.Data.ID),
			BasePriceUSD:  num(a.BaseTokenPriceUSD),
			QuotePriceUSD: num(a.QuoteTokenPriceUSD),
			ReserveUSD:    num(a.ReserveInUSD),
			VolumeUSD24h:  num(a.VolumeUSD["h24"]),
			Txns:          map[string]TxnCounts{},
			PriceChange:   map[string]float64{},
			PoolCreatedAt: created,
		}
		for k, v := range a.Transactions {
			p.Txns[k] = TxnCounts{Buys: v.Buys, Sells: v.Sells}
		}
		for k, v := range a.PriceChangePercentage {
			p.PriceChange[k] = num(v)
		}
		if m := feeInName.FindStringSubmatch(a.Name); m != nil {
			if f, err := strconv.ParseFloat(m[1], 64); err == nil {
				p.FeeBps = int(f*100 + 0.5)
			}
		}
		p.PriceUSD, p.Buys1h, p.Sells1h, p.PriceChange1h = p.BasePriceUSD, p.Txns["h1"].Buys, p.Txns["h1"].Sells, p.PriceChange["h1"]
		pools = append(pools, p)
	}
	return pools, nil
}

type relationship struct {
	Data struct {
		ID string `json:"id"`
	} `json:"data"`
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			if err := c.sleep(ctx, backoff(attempt, lastErr)); err != nil {
				return err
			}
		}
		if err := c.limiter.wait(ctx, c.sleep); err != nil {
			return err
		}
		body, err := c.do(ctx, path)
		if err == nil {
			if err := json.Unmarshal(body, out); err != nil {
				return fmt.Errorf("coingecko: decode: %w", err)
			}
			return nil
		}
		lastErr = err
		if !retryable(err) {
			return err
		}
		if errors.Is(err, ErrRateLimited) {
			// Pause ALL callers sharing this client, not just this request:
			// retrying sooner only burns more of the provider's quota.
			c.limiter.penalize(rateLimitPause(err))
		}
	}
	return fmt.Errorf("coingecko: giving up after %d retries: %w", c.maxRetries, lastErr)
}

// retryAfterError carries a server-provided Retry-After hint.
type retryAfterError struct {
	err   error
	after time.Duration
}

func (e *retryAfterError) Error() string { return e.err.Error() }
func (e *retryAfterError) Unwrap() error { return e.err }

func (c *Client) do(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	if c.mode == ModePro {
		req.Header.Set("Accept", "application/json")
		req.Header.Set("x-cg-pro-api-key", c.apiKey)
	} else {
		req.Header.Set("Accept", "application/json;version=20230203")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("coingecko: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return body, nil
	}
	b := string(body)
	if len(b) > 300 {
		b = b[:300]
	}
	apiErr := &APIError{Status: resp.StatusCode, Body: b}
	if resp.StatusCode == http.StatusTooManyRequests {
		after, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return nil, &retryAfterError{err: fmt.Errorf("%w: %w", ErrRateLimited, apiErr), after: time.Duration(after) * time.Second}
	}
	return nil, apiErr
}

func retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == http.StatusTooManyRequests || apiErr.Status >= 500
	}
	return true // network errors
}

// backoff: exponential 1s, 2s, 4s... (cap 30s) with ±20% jitter; Retry-After wins if larger.
func backoff(attempt int, err error) time.Duration {
	d := time.Second << (attempt - 1)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	d = time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
	var ra *retryAfterError
	if errors.As(err, &ra) && ra.after > d {
		d = ra.after
	}
	return d
}

// rateLimitPause: Retry-After if the server sent one, else 30s.
func rateLimitPause(err error) time.Duration {
	var ra *retryAfterError
	if errors.As(err, &ra) && ra.after > 0 {
		return ra.after
	}
	return 30 * time.Second
}

// limiter spaces requests evenly: at most ratePerMinute calls per minute.
type limiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func newLimiter(ratePerMinute int) *limiter {
	return &limiter{interval: time.Minute / time.Duration(ratePerMinute)}
}

func (l *limiter) wait(ctx context.Context, sleep func(context.Context, time.Duration) error) error {
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	wait := l.next.Sub(now)
	l.next = l.next.Add(l.interval)
	l.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	return sleep(ctx, wait)
}

// penalize delays every future request until at least now+d.
func (l *limiter) penalize(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if until := time.Now().Add(d); until.After(l.next) {
		l.next = until
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func stripNetwork(id string) string {
	return strings.TrimPrefix(id, network+"_")
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// num parses a decimal string. Missing or invalid values become NaN ("unknown"),
// never 0: a missing reserve must not be mistaken for zero liquidity.
func num(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

// TokenInfo is the token-level data behind the verdict card. Strings keep the
// API's own vocabulary ("yes"/"no"/"unknown") for authorities.
type TokenInfo struct {
	Symbol, Name    string
	Decimals        *int
	MintAuthority   string  // tokens/{addr}/info: mint_authority
	FreezeAuthority string  // tokens/{addr}/info: freeze_authority
	Top10Pct        float64 // tokens/{addr}/info: holders.distribution_percentage.top_10 (NaN if unknown)
	HolderCount     int
	FDVUSD          float64 // tokens/{addr}: fdv_usd (NaN if unknown)
	ReserveUSD      float64 // tokens/{addr}: total_reserve_in_usd
}

// TokenInfo calls tokens/{addr} and tokens/{addr}/info (two requests).
func (c *Client) TokenInfo(ctx context.Context, mint string) (TokenInfo, error) {
	var tok struct {
		Data struct {
			Attributes struct {
				Symbol       string  `json:"symbol"`
				Name         string  `json:"name"`
				Decimals     *int    `json:"decimals"`
				FDVUSD       *string `json:"fdv_usd"`
				TotalReserve string  `json:"total_reserve_in_usd"`
			} `json:"attributes"`
		} `json:"data"`
	}
	base := fmt.Sprintf("%s/networks/%s/tokens/%s", c.pathPrefix, network, url.PathEscape(mint))
	if err := c.get(ctx, base, &tok); err != nil {
		return TokenInfo{}, err
	}
	a := tok.Data.Attributes
	out := TokenInfo{Symbol: a.Symbol, Name: a.Name, Decimals: a.Decimals, ReserveUSD: num(a.TotalReserve), FDVUSD: math.NaN(), Top10Pct: math.NaN()}
	if a.FDVUSD != nil && *a.FDVUSD != "" {
		out.FDVUSD = num(*a.FDVUSD)
	}
	var info struct {
		Data struct {
			Attributes struct {
				MintAuthority   *string `json:"mint_authority"`
				FreezeAuthority *string `json:"freeze_authority"`
				Holders         *struct {
					Count        int               `json:"count"`
					Distribution map[string]string `json:"distribution_percentage"`
				} `json:"holders"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := c.get(ctx, base+"/info", &info); err != nil {
		return out, nil // the token call succeeded; authorities stay unknown
	}
	ia := info.Data.Attributes
	if ia.MintAuthority != nil {
		out.MintAuthority = *ia.MintAuthority
	}
	if ia.FreezeAuthority != nil {
		out.FreezeAuthority = *ia.FreezeAuthority
	}
	if ia.Holders != nil {
		out.HolderCount = ia.Holders.Count
		if v, ok := ia.Holders.Distribution["top_10"]; ok && v != "" {
			out.Top10Pct = num(v)
		}
	}
	return out, nil
}
