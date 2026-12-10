// Package domain holds EXIT's core types and validation rules. These types
// are the wire contract of the HTTP API (see docs/api.md); keep them in sync
// with mobile/src/lib/api/types.ts.
package domain

import (
	"errors"
	"strconv"
	"time"
)

type Platform string

const (
	PlatformAndroid Platform = "android"
	PlatformIOS     Platform = "ios"
)

type RiskLevel string

const (
	RiskLow      RiskLevel = "low"
	RiskElevated RiskLevel = "elevated"
	RiskHigh     RiskLevel = "high"
	RiskCritical RiskLevel = "critical"
)

func (r RiskLevel) Valid() bool {
	switch r {
	case RiskLow, RiskElevated, RiskHigh, RiskCritical:
		return true
	}
	return false
}

// Device is a push-notification target owned by a wallet.
type Device struct {
	ID        int64     `json:"id"`
	Wallet    string    `json:"wallet"`
	PushToken string    `json:"pushToken"`
	Platform  Platform  `json:"platform"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Watch is a token a wallet asked EXIT to monitor.
type Watch struct {
	ID        int64     `json:"id"`
	Wallet    string    `json:"wallet"`
	Mint      string    `json:"mint"`
	Symbol    string    `json:"symbol,omitempty"`
	Name      string    `json:"name,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// WatchedToken is the Phase 1 name for Watch, kept for the deprecated routes.
type WatchedToken = Watch

// TokenMeta is cached token metadata.
type TokenMeta struct {
	Mint     string `json:"mint"`
	Symbol   string `json:"symbol,omitempty"`
	Name     string `json:"name,omitempty"`
	Decimals *int   `json:"decimals,omitempty"`
}

// Holding is one non-zero token balance of a wallet.
type Holding struct {
	Mint         string `json:"mint"`
	Amount       string `json:"amount"` // base units
	Decimals     int    `json:"decimals"`
	UIAmount     string `json:"uiAmount"`
	TokenProgram string `json:"tokenProgram"`
	Symbol       string `json:"symbol,omitempty"`
	Name         string `json:"name,omitempty"`
	WatchID      *int64 `json:"watchId,omitempty"`
}

// MarketStatus explains why market data may be missing.
type MarketStatus string

const (
	MarketOK            MarketStatus = "ok"
	MarketNotConfigured MarketStatus = "not_configured"
	MarketUnavailable   MarketStatus = "unavailable"
	MarketNoPools       MarketStatus = "no_pools"
)

// Market is aggregated pool data for a token.
type Market struct {
	PriceUSD       float64   `json:"priceUsd"`
	LiquidityUSD   float64   `json:"liquidityUsd"`
	Volume24hUSD   float64   `json:"volume24hUsd"`
	PriceChange1h  float64   `json:"priceChange1hPct"`
	Buys1h         int       `json:"buys1h"`
	Sells1h        int       `json:"sells1h"`
	PoolCount      int       `json:"poolCount"`
	TopPoolAddress string    `json:"topPoolAddress"`
	TopPoolDEX     string    `json:"topPoolDex"`
	ObservedAt     time.Time `json:"observedAt"`
}

// TokenDetail is the GET /v1/token/{mint} response.
type TokenDetail struct {
	TokenMeta
	Market       *Market      `json:"market"`
	MarketStatus MarketStatus `json:"marketStatus"`
	Risk         *Alert       `json:"risk"` // latest alert, if any
	Alerts       []Alert      `json:"alerts"`
	Watch        *Watch       `json:"watch"` // present when ?wallet= watches it
	Demo         bool         `json:"demo"`
}

type SellStatus string

const (
	SellSubmitted SellStatus = "submitted"
	SellConfirmed SellStatus = "confirmed"
	SellFinalized SellStatus = "finalized"
	SellFailed    SellStatus = "failed"
)

// Sell is a user-signed sell EXIT relayed to the network.
type Sell struct {
	Signature  string     `json:"signature"`
	Wallet     string     `json:"wallet"`
	QuoteID    string     `json:"quoteId"`
	InputMint  string     `json:"inputMint"`
	OutputMint string     `json:"outputMint"`
	InAmount   string     `json:"inAmount"`
	OutAmount  string     `json:"outAmount"`
	Status     SellStatus `json:"status"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

// Alert is a risk signal raised for a token. Alerts are heuristics, not
// predictions or financial advice; Reason must describe the observed data.
type Alert struct {
	ID        int64     `json:"id"`
	Mint      string    `json:"mint"`
	Level     RiskLevel `json:"level"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"createdAt"`
}

// ExitQuote is EXIT's summary of a Jupiter quote. Amounts are base-unit
// integers encoded as strings to avoid float/precision loss in JSON.
type ExitQuote struct {
	QuoteID        string    `json:"quoteId"`
	InputMint      string    `json:"inputMint"`
	OutputMint     string    `json:"outputMint"`
	InAmount       string    `json:"inAmount"`
	OutAmount      string    `json:"outAmount"`
	MinOutAmount   string    `json:"minOutAmount"`
	SlippageBps    int       `json:"slippageBps"`
	PriceImpactPct string    `json:"priceImpactPct"`
	RouteLabels    []string  `json:"routeLabels"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

// UnsignedExitTransaction is a serialized, UNSIGNED transaction for the user's
// wallet to review and sign on-device. The backend never signs.
type UnsignedExitTransaction struct {
	QuoteID              string `json:"quoteId"`
	Wallet               string `json:"wallet"`
	TransactionBase64    string `json:"transactionBase64"`
	LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
}

var (
	ErrInvalidAddress = errors.New("invalid Solana address")
	ErrInvalidAmount  = errors.New("amount must be a positive integer in base units")
)

// ValidateAddress checks that s is a base58-encoded 32-byte public key.
func ValidateAddress(s string) error {
	if len(s) < 32 || len(s) > 44 {
		return ErrInvalidAddress
	}
	b, err := decodeBase58(s)
	if err != nil || len(b) != 32 {
		return ErrInvalidAddress
	}
	return nil
}

// ValidateAmount checks a base-unit token amount string (u64).
func ValidateAmount(s string) error {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 {
		return ErrInvalidAmount
	}
	return nil
}

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var base58Index = func() (idx [256]int) {
	for i := range idx {
		idx[i] = -1
	}
	for i, c := range base58Alphabet {
		idx[c] = i
	}
	return
}()

func decodeBase58(s string) ([]byte, error) {
	out := []byte{}
	for i := 0; i < len(s); i++ {
		v := base58Index[s[i]]
		if v < 0 {
			return nil, ErrInvalidAddress
		}
		carry := v
		for j := len(out) - 1; j >= 0; j-- {
			carry += int(out[j]) * 58
			out[j] = byte(carry & 0xff)
			carry >>= 8
		}
		for carry > 0 {
			out = append([]byte{byte(carry & 0xff)}, out...)
			carry >>= 8
		}
	}
	for i := 0; i < len(s) && s[i] == '1'; i++ {
		out = append([]byte{0}, out...)
	}
	return out, nil
}
