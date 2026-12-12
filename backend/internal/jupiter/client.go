// Package jupiter is a minimal client for the Jupiter Swap API.
//
// SECURITY: this package only requests UNSIGNED transactions. EXIT's backend
// holds no keys and never signs; the user's wallet signs on-device.
package jupiter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	baseURL  string
	priceURL string
	apiKey   string
	http     *http.Client
	now      func() time.Time
}

func New(baseURL, apiKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{baseURL: baseURL, apiKey: apiKey, http: httpClient, now: time.Now,
		priceURL: "https://api.jup.ag/price/v3"}
}

// WithPriceURL overrides the Price API base (tests, self-hosted).
func (c *Client) WithPriceURL(u string) *Client { c.priceURL = strings.TrimRight(u, "/"); return c }

// Price is a USD price and decimals from Jupiter's Price API.
type Price struct {
	USD      float64
	Decimals int
	BlockID  uint64
}

// Prices returns USD prices and decimals for mints (missing mints are omitted).
func (c *Client) Prices(ctx context.Context, mints ...string) (map[string]Price, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.priceURL+"?ids="+url.QueryEscape(strings.Join(mints, ",")), nil)
	if err != nil {
		return nil, err
	}
	body, err := c.do(req)
	if err != nil {
		return nil, err
	}
	var raw map[string]*struct {
		USDPrice float64 `json:"usdPrice"`
		Decimals int     `json:"decimals"`
		BlockID  uint64  `json:"blockId"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("jupiter: decode prices: %w", err)
	}
	out := map[string]Price{}
	for m, p := range raw {
		if p != nil && p.USDPrice > 0 {
			out[m] = Price{USD: p.USDPrice, Decimals: p.Decimals, BlockID: p.BlockID}
		}
	}
	return out, nil
}

type QuoteRequest struct {
	InputMint   string
	OutputMint  string
	Amount      string // base units
	SlippageBps int
}

// Quote is the subset of Jupiter's quote response EXIT reads. Raw keeps the
// full, unmodified response, which must be passed back verbatim to /swap.
type Quote struct {
	InputMint            string `json:"inputMint"`
	OutputMint           string `json:"outputMint"`
	InAmount             string `json:"inAmount"`
	OutAmount            string `json:"outAmount"`
	OtherAmountThreshold string `json:"otherAmountThreshold"`
	SlippageBps          int    `json:"slippageBps"`
	PriceImpactPct       string `json:"priceImpactPct"` // fraction, e.g. "0.0123" = 1.23%
	ContextSlot          uint64 `json:"contextSlot"`
	SwapUSDValue         string `json:"swapUsdValue"`
	RoutePlan            []struct {
		Percent  float64 `json:"percent"`
		SwapInfo struct {
			AMMKey    string  `json:"ammKey"`
			Label     string  `json:"label"`
			InputMint string  `json:"inputMint"`
			InAmount  string  `json:"inAmount"`
			OutAmount string  `json:"outAmount"`
			FeeAmount *string `json:"feeAmount"`
			FeeMint   *string `json:"feeMint"`
		} `json:"swapInfo"`
	} `json:"routePlan"`

	Raw      json.RawMessage `json:"-"`
	QuotedAt time.Time       `json:"-"` // when EXIT received the quote
}

func (q Quote) RouteLabels() []string {
	labels := make([]string, 0, len(q.RoutePlan))
	for _, r := range q.RoutePlan {
		labels = append(labels, r.SwapInfo.Label)
	}
	return labels
}

type SwapTransaction struct {
	TransactionBase64    string `json:"swapTransaction"`
	LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
}

// APIError is returned when Jupiter responds with a non-2xx status.
type APIError struct {
	Status    int
	Body      string
	ErrorCode string // Jupiter's errorCode, e.g. COULD_NOT_FIND_ANY_ROUTE
}

func (e *APIError) Error() string { return fmt.Sprintf("jupiter: HTTP %d: %s", e.Status, e.Body) }

// ErrNoRoute: Jupiter found no executable route (untradable token, no
// liquidity for this size, or the route cannot consume the full amount).
var ErrNoRoute = errors.New("jupiter: no route for this token and amount")

func (e *APIError) Unwrap() error {
	switch e.ErrorCode {
	case "COULD_NOT_FIND_ANY_ROUTE", "NO_ROUTES_FOUND", "TOKEN_NOT_TRADABLE",
		"ROUTE_PLAN_DOES_NOT_CONSUME_ALL_THE_AMOUNT", "MARKET_NOT_FOUND", "NOT_ENOUGH_LIQUIDITY":
		return ErrNoRoute
	}
	return nil
}

func (c *Client) Quote(ctx context.Context, r QuoteRequest) (Quote, error) {
	q := url.Values{}
	q.Set("inputMint", r.InputMint)
	q.Set("outputMint", r.OutputMint)
	q.Set("amount", r.Amount)
	q.Set("slippageBps", strconv.Itoa(r.SlippageBps))
	q.Set("swapMode", "ExactIn")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/quote?"+q.Encode(), nil)
	if err != nil {
		return Quote{}, err
	}
	body, err := c.do(req)
	if err != nil {
		return Quote{}, err
	}
	var out Quote
	if err := json.Unmarshal(body, &out); err != nil {
		return Quote{}, fmt.Errorf("jupiter: decode quote: %w", err)
	}
	if out.OutAmount == "" || out.InputMint != r.InputMint || out.OutputMint != r.OutputMint {
		return Quote{}, fmt.Errorf("jupiter: quote does not match request")
	}
	out.Raw = body
	out.QuotedAt = c.now()
	return out, nil
}

// BuildSwapTransaction asks Jupiter for an UNSIGNED swap transaction in which
// userPublicKey is the fee payer and sole required signer.
func (c *Client) BuildSwapTransaction(ctx context.Context, quote Quote, userPublicKey string) (SwapTransaction, error) {
	payload, err := json.Marshal(map[string]any{
		"quoteResponse":           quote.Raw,
		"userPublicKey":           userPublicKey,
		"wrapAndUnwrapSol":        true,
		"dynamicComputeUnitLimit": true,
		// Automatic priority fee, capped: thin-pool exits are time-critical.
		"prioritizationFeeLamports": map[string]any{
			"priorityLevelWithMaxLamports": map[string]any{"priorityLevel": "veryHigh", "maxLamports": 1_000_000},
		},
	})
	if err != nil {
		return SwapTransaction{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/swap", bytes.NewReader(payload))
	if err != nil {
		return SwapTransaction{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	body, err := c.do(req)
	if err != nil {
		return SwapTransaction{}, err
	}
	var out SwapTransaction
	if err := json.Unmarshal(body, &out); err != nil {
		return SwapTransaction{}, fmt.Errorf("jupiter: decode swap: %w", err)
	}
	if _, err := base64.StdEncoding.DecodeString(out.TransactionBase64); err != nil || out.TransactionBase64 == "" {
		return SwapTransaction{}, fmt.Errorf("jupiter: swap response has no valid transaction")
	}
	return out, nil
}

func (c *Client) do(req *http.Request) ([]byte, error) {
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("x-api-key", c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jupiter: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("jupiter: read body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			ErrorCode string `json:"errorCode"`
		}
		_ = json.Unmarshal(body, &e)
		return nil, &APIError{Status: resp.StatusCode, Body: truncate(string(body), 300), ErrorCode: e.ErrorCode}
	}
	return body, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
