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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func New(baseURL, apiKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{baseURL: baseURL, apiKey: apiKey, http: httpClient}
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
	PriceImpactPct       string `json:"priceImpactPct"`
	RoutePlan            []struct {
		SwapInfo struct {
			Label string `json:"label"`
		} `json:"swapInfo"`
	} `json:"routePlan"`

	Raw json.RawMessage `json:"-"`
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
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("jupiter: HTTP %d: %s", e.Status, e.Body) }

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
		return nil, &APIError{Status: resp.StatusCode, Body: truncate(string(body), 300)}
	}
	return body, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
