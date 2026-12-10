// Package coingecko is a minimal client for CoinGecko's on-chain (GeckoTerminal)
// endpoints on the paid (Analyst) API.
//
// The API key is sent only from the backend; it must never reach the app.
// NOTE: response shapes are taken from CoinGecko's documented JSON:API format
// and have not yet been verified against the live API with a real key.
package coingecko

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const network = "solana"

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

func (c *Client) Configured() bool { return c.apiKey != "" }

// Pool is EXIT's normalized view of a liquidity pool.
type Pool struct {
	Address       string
	Name          string
	DEX           string
	PriceUSD      float64
	ReserveUSD    float64 // total liquidity
	VolumeUSD24h  float64
	Buys1h        int
	Sells1h       int
	PriceChange1h float64
	PoolCreatedAt time.Time
}

type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("coingecko: HTTP %d: %s", e.Status, e.Body) }

// TokenPools returns the top pools for a Solana token mint.
func (c *Client) TokenPools(ctx context.Context, mint string) ([]Pool, error) {
	path := fmt.Sprintf("/onchain/networks/%s/tokens/%s/pools", network, url.PathEscape(mint))
	var resp struct {
		Data []struct {
			Attributes struct {
				Address               string            `json:"address"`
				Name                  string            `json:"name"`
				BaseTokenPriceUSD     string            `json:"base_token_price_usd"`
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
				DEX struct {
					Data struct {
						ID string `json:"id"`
					} `json:"data"`
				} `json:"dex"`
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
		pools = append(pools, Pool{
			Address:       a.Address,
			Name:          a.Name,
			DEX:           d.Relationships.DEX.Data.ID,
			PriceUSD:      num(a.BaseTokenPriceUSD),
			ReserveUSD:    num(a.ReserveInUSD),
			VolumeUSD24h:  num(a.VolumeUSD["h24"]),
			Buys1h:        a.Transactions["h1"].Buys,
			Sells1h:       a.Transactions["h1"].Sells,
			PriceChange1h: num(a.PriceChangePercentage["h1"]),
			PoolCreatedAt: created,
		})
	}
	return pools, nil
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	if !c.Configured() {
		return fmt.Errorf("coingecko: COINGECKO_API_KEY not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-cg-pro-api-key", c.apiKey)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("coingecko: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b := string(body)
		if len(b) > 300 {
			b = b[:300]
		}
		return &APIError{Status: resp.StatusCode, Body: b}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("coingecko: decode: %w", err)
	}
	return nil
}

func num(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}
