// Package domain holds EXIT's core types and validation rules. These types
// are the wire contract of the HTTP API (see docs/api.md); keep them in sync
// with mobile/src/lib/api/types.ts.
package domain

import (
	"encoding/json"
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
	Rule      WatchRule `json:"rule"`
	ArmedAt   time.Time `json:"armedAt"`
}

// WatchRule is the trigger a watch evaluates every poll. One type ships:
// "liquidity_drop" fires when the liquidity index falls DropPct below its
// trailing maximum over WindowMin minutes.
type WatchRule struct {
	Type      string  `json:"type"`
	DropPct   float64 `json:"dropPct"`
	WindowMin int     `json:"windowMin"`
}

const RuleLiquidityDrop = "liquidity_drop"

// DefaultWatchRule is the build-spec default: 25% below the 60-minute trailing max.
func DefaultWatchRule() WatchRule {
	return WatchRule{Type: RuleLiquidityDrop, DropPct: 25, WindowMin: 60}
}

// Validate fills defaults and bounds-checks a client-supplied rule.
func (r *WatchRule) Validate() error {
	if r.Type == "" {
		r.Type = RuleLiquidityDrop
	}
	if r.Type != RuleLiquidityDrop {
		return errors.New(`rule.type must be "liquidity_drop"`)
	}
	if r.DropPct == 0 {
		r.DropPct = 25
	}
	if r.WindowMin == 0 {
		r.WindowMin = 60
	}
	if r.DropPct < 5 || r.DropPct > 90 {
		return errors.New("rule.dropPct must be between 5 and 90")
	}
	if r.WindowMin < 5 || r.WindowMin > 240 {
		return errors.New("rule.windowMin must be between 5 and 240")
	}
	return nil
}

// WatchState is the trigger-suppression state of one watch (columns of watches).
type WatchState struct {
	Watch
	FloorReserveUSD *float64  // total reserve at the first evaluation; nil = not yet observed
	BelowCount      int       // consecutive evaluations below the threshold
	ResetAt         time.Time // trailing max considers samples at/after this
	LastAlertAt     time.Time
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
	Amount       string `json:"amount"`     // base units
	BalanceRaw   string `json:"balanceRaw"` // build spec name for Amount
	Decimals     int    `json:"decimals"`
	UIAmount     string `json:"uiAmount"`
	TokenProgram string `json:"tokenProgram"`
	Symbol       string `json:"symbol,omitempty"`
	Name         string `json:"name,omitempty"`
	WatchID      *int64 `json:"watchId,omitempty"`
	Watched      bool   `json:"watched"`
	// Position analytics (nil when market data is unavailable for the token).
	PriceUSD    *float64     `json:"priceUsd"`
	ValueUSD    *float64     `json:"valueUsd"`
	Thickness   *float64     `json:"thickness"` // 0..100 = min(100, 100·safeSizeUsd/valueUsd)
	SafeSizeUSD *float64     `json:"safeSizeUsd"`
	ExitCostPct *ExitCostPct `json:"exitCostPct"`
	Demo        bool         `json:"demo,omitempty"`
}

// ExitCostPct is the modelled round-trip cost (price impact + fee, percent) of
// selling 25%, 50% and all of a position.
type ExitCostPct struct {
	At25   float64 `json:"at25"`
	At50   float64 `json:"at50"`
	AtFull float64 `json:"atFull"`
}

// VerdictRow is one line of evidence on the token verdict card. Field names
// the CoinGecko attribute the value came from (shown as a caption).
type VerdictRow struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Value    string `json:"value"`
	Severity string `json:"severity"` // "ok" | "warn" | "alarm" | "unknown"
	Field    string `json:"field"`
}

// PoolSummary is one pool on the verdict card.
type PoolSummary struct {
	DEX        string  `json:"dex"`
	Address    string  `json:"address"`
	ReserveUSD float64 `json:"reserveUsd"`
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
	// Verdict card (build spec). Thickness here is market-level (position
	// thickness needs the position; the app computes it from safeSizeUsd).
	PriceUSD    *float64      `json:"priceUsd"`
	SafeSizeUSD *float64      `json:"safeSizeUsd"`
	Rows        []VerdictRow  `json:"rows"`
	Pools       []PoolSummary `json:"pools"`
	Attribution string        `json:"attribution"`
	DemoLabel   string        `json:"demoLabel,omitempty"`
	// Intelligence (M3): liquidity, trend, risk classification, ice thickness,
	// exit cost, safe exit size, freshness and explanation. Nil when the
	// liquidity engine is not running.
	Intelligence *Intelligence `json:"intelligence"`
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

	// Build spec sell flow: the wallet signs and sends; EXIT confirms.
	Source        string     `json:"source"`            // "wallet" (wallet submitted) | "relay" (EXIT relayed)
	AlertID       *int64     `json:"alertId,omitempty"` // the alert the user acted on
	Confirmed     bool       `json:"confirmed"`         // landed (confirmed or finalized) without error
	Slot          *uint64    `json:"slot,omitempty"`    // slot it landed in
	SoldTokens    *float64   `json:"soldTokens,omitempty"`
	OutUSDC       *float64   `json:"outUsdc"` // USDC that actually arrived (from the confirmed tx)
	RepriceDueAt  *time.Time `json:"repriceDueAt,omitempty"`
	ValueLaterUSD *float64   `json:"valueLaterUsd,omitempty"` // the sold tokens, re-priced an hour later
	SavedUSD      *float64   `json:"savedUsd,omitempty"`      // outUsdc - valueLaterUsd
}

// Alert is a risk signal raised for a token. Alerts are heuristics, not
// predictions or financial advice; Reason must describe the observed data.
type Alert struct {
	ID           int64           `json:"id"`
	Mint         string          `json:"mint"`
	Level        RiskLevel       `json:"level"`
	Reason       string          `json:"reason"`
	CreatedAt    time.Time       `json:"createdAt"`
	WatchID      *int64          `json:"watchId,omitempty"`
	Source       string          `json:"source"`                 // "engine" | "demo"
	Kind         string          `json:"kind,omitempty"`         // threshold_crossing, sudden_withdrawal, ...
	Measurements json.RawMessage `json:"measurements,omitempty"` // values the alert was based on
	ObservedAt   *time.Time      `json:"observedAt,omitempty"`   // market observation time
}

// AlertInput is what the alerting service persists and pushes.
type AlertInput struct {
	Mint         string
	WatchID      int64  // 0 = token-wide engine alert
	Wallet       string // set with WatchID: only this wallet's devices are notified
	Title        string // push title override ("" = default)
	PushData     map[string]string
	Level        RiskLevel
	Reason       string
	Source       string
	Kind         string
	Measurements map[string]any
	ObservedAt   *time.Time
	// liquidity_drop rule values (build spec alerts table); nil for other kinds.
	FromIndex, ToIndex, DropPct *float64
}

// AlertState is the per-token alert engine state (table alert_state).
type AlertState struct {
	Mint                string
	Level               RiskLevel // level classified at the last evaluation ("" = none)
	LastAlertLevel      RiskLevel
	LastAlertAt         time.Time
	LastAlertWithdrawal float64 // max window withdrawal (%) when we last alerted
	Consecutive         int     // consecutive evaluations with a 5m withdrawal ≥ the deterioration step
	UpdatedAt           time.Time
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
	SlippageReason string    `json:"slippageReason,omitempty"`
	PriceImpactPct string    `json:"priceImpactPct"`
	RouteLabels    []string  `json:"routeLabels"`
	ExpiresAt      time.Time `json:"expiresAt"`
	// M4: freshness, route detail and assessment. The quote is an executable
	// estimate, not a guarantee: the transaction fails rather than return less
	// than MinOutAmount.
	QuotedAt    time.Time        `json:"quotedAt"`
	ContextSlot uint64           `json:"contextSlot"`
	Routes      []QuoteRoute     `json:"routes"`
	Assessment  *QuoteAssessment `json:"assessment"`
	Disclaimer  string           `json:"disclaimer"`

	// Build spec contract: the transaction is built at tap time, returned
	// UNSIGNED with the quote, and signed AND sent by the wallet
	// (signAndSendTransactions). The backend never signs.
	OutUSDC              *float64 `json:"outUsdc"`              // expected USDC out (UI units); nil when the output is not USDC
	RouteLabel           string   `json:"routeLabel"`           // "Raydium > Orca"
	UnsignedTxBase64     string   `json:"unsignedTxBase64"`     // versioned transaction, fee payer = the wallet
	LastValidBlockHeight uint64   `json:"lastValidBlockHeight"` // the transaction is dead after this height
}

// UnsignedExitTransaction is a serialized, UNSIGNED transaction for the user's
// wallet to review and sign on-device. The backend never signs.
type UnsignedExitTransaction struct {
	QuoteID              string `json:"quoteId"`
	Wallet               string `json:"wallet"`
	TransactionBase64    string `json:"transactionBase64"`
	LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
	// M5: the transaction is built from the REVIEWED quote, so this minimum
	// (what the user saw) is enforced on-chain. Before building, EXIT
	// re-quotes; RevalidatedOutAmount is that fresh estimate.
	MinOutAmount         string    `json:"minOutAmount"`
	RevalidatedOutAmount string    `json:"revalidatedOutAmount"`
	RevalidatedAt        time.Time `json:"revalidatedAt"`
}

// MintUSDC is mainnet USDC, the asset sells exit into.
const MintUSDC = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"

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

// ---- Liquidity intelligence (M3) -------------------------------------------
// Formulas: docs/intelligence.md. All percentages are in percent units
// (12.5 means 12.5%). Pointers are nil when the value cannot be computed
// from the available data - never a fabricated zero.

type RiskStatus string

const (
	StatusNormal           RiskStatus = "normal"
	StatusElevated         RiskStatus = "elevated"
	StatusSignificant      RiskStatus = "significant"
	StatusCritical         RiskStatus = "critical"
	StatusInsufficientData RiskStatus = "insufficient_data"
	// StatusStale (M4): data exists but is older than the stale threshold.
	// In M3 this case was reported as insufficient_data.
	StatusStale RiskStatus = "stale_data"
)

type FreshnessStatus string

const (
	Fresh   FreshnessStatus = "fresh"
	Stale   FreshnessStatus = "stale"
	Missing FreshnessStatus = "missing"
)

type Freshness struct {
	Status         FreshnessStatus `json:"status"`
	LastObservedAt *time.Time      `json:"lastObservedAt"`
	AgeSeconds     *float64        `json:"ageSeconds"`
	StaleAfterSecs float64         `json:"staleAfterSeconds"`
}

type ExcludedPool struct {
	PoolAddress string `json:"poolAddress"`
	Reason      string `json:"reason"`
}

type LiquidityNow struct {
	USD             float64        `json:"usd"`             // Σ pool reserves (both sides), included fresh pools
	TokenSideUSD    float64        `json:"tokenSideUsd"`    // Σ reserve/2: depth available to absorb sells
	PriceUSD        *float64       `json:"priceUsd"`        // deepest included pool
	PoolCount       int            `json:"poolCount"`       // included in aggregates
	MissingInLatest []string       `json:"missingInLatest"` // pools seen recently but not in the latest fetch (not counted as zero)
	ExcludedPools   []ExcludedPool `json:"excludedPools"`
	TopPoolAddress  string         `json:"topPoolAddress"`
	TopPoolDEX      string         `json:"topPoolDex"`
	Buys1h          *int           `json:"buys1h"`
	Sells1h         *int           `json:"sells1h"`
	Volume24hUSD    *float64       `json:"volume24hUsd"`
}

// WindowChange compares now with ~Window ago over pools observed at both times.
type WindowChange struct {
	Window             string     `json:"window"`           // "5m" | "15m" | "1h"
	WithdrawalPct      *float64   `json:"withdrawalPct"`    // price-adjusted liquidity removed (negative = added)
	NominalChangePct   *float64   `json:"nominalChangePct"` // raw USD reserve change (includes price effect)
	PriceChangePct     *float64   `json:"priceChangePct"`   // token price change
	Coverage           *float64   `json:"coverage"`         // share of then-liquidity matched now (0..1)
	ComparedAt         *time.Time `json:"comparedAt"`       // timestamp of the earlier observation
	InsufficientReason string     `json:"insufficientReason,omitempty"`
}

type ExitEstimate struct {
	SizeUSD     float64 `json:"sizeUsd"`
	SlippagePct float64 `json:"slippagePct"` // price impact
	CostPct     float64 `json:"costPct"`     // impact + pool fee
	CostUSD     float64 `json:"costUsd"`
}

type ExitAnalysis struct {
	FeeBps         int            `json:"feeBps"`
	FeeAssumed     bool           `json:"feeAssumed"`
	Estimates      []ExitEstimate `json:"estimates"`
	SafeExitUSD    *float64       `json:"safeExitUsd"`    // largest sell with total cost ≤ MaxCostPct
	SafeExitTokens *float64       `json:"safeExitTokens"` // same, in token units
	MaxCostPct     float64        `json:"maxCostPct"`
	Model          string         `json:"model"`
}

type Abnormality struct {
	ZScore        *float64 `json:"zScore"`
	Abnormal      bool     `json:"abnormal"`
	SamplesUsed   int      `json:"samplesUsed"`
	BaselineMean  *float64 `json:"baselineMeanPct"`
	BaselineStdev *float64 `json:"baselineStdevPct"`
}

type Classification struct {
	Status      RiskStatus `json:"status"`
	Level       RiskLevel  `json:"level,omitempty"` // alert level this status maps to ("" for normal/insufficient)
	Explanation []string   `json:"explanation"`
	Signals     []string   `json:"signals"` // machine-readable reasons
}

// DataQuality (M4) states how much the intelligence can be trusted.
// It never changes the M3 formulas; see docs/intelligence.md "Confidence".
type DataQuality struct {
	Confidence       string   `json:"confidence"`       // high | medium | low | none
	Score            float64  `json:"score"`            // 0..1
	PoolCoverage     *float64 `json:"poolCoverage"`     // share of recently seen liquidity present in the latest observation
	WindowsAvailable int      `json:"windowsAvailable"` // windows (of 3) with adequate coverage
	Reasons          []string `json:"reasons"`
}

type Intelligence struct {
	Mint             string         `json:"mint"`
	ComputedAt       time.Time      `json:"computedAt"`
	Freshness        Freshness      `json:"freshness"`
	Liquidity        LiquidityNow   `json:"liquidity"`
	Trend            []WindowChange `json:"trend"`
	Abnormal         Abnormality    `json:"abnormalWithdrawal"`
	PriceVsLiquidity string         `json:"priceVsLiquidity"`
	Exit             ExitAnalysis   `json:"exit"`
	StabilityScore   *float64       `json:"stabilityScore"` // 0..100
	IceThickness     *float64       `json:"iceThickness"`   // 0..100
	IceLabel         string         `json:"iceLabel"`       // thick | firm | thin | cracking | unknown
	Classification   Classification `json:"classification"`
	DataQuality      DataQuality    `json:"dataQuality"`
	Source           string         `json:"source"`
	Demo             bool           `json:"demo"`
	Disclaimer       string         `json:"disclaimer"`
}

// MaxWithdrawalPct returns the largest known withdrawal across windows (nil if none).
func (in Intelligence) MaxWithdrawalPct() *float64 {
	var best *float64
	for _, w := range in.Trend {
		if w.WithdrawalPct != nil && (best == nil || *w.WithdrawalPct > *best) {
			v := *w.WithdrawalPct
			best = &v
		}
	}
	return best
}

// Window returns the trend entry for a window label, if present.
func (in Intelligence) Window(label string) (WindowChange, bool) {
	for _, w := range in.Trend {
		if w.Window == label {
			return w, true
		}
	}
	return WindowChange{}, false
}

// ---- Execution quotes (M4) -----------------------------------------------------

// QuoteRoute is one hop/split of a Jupiter route.
type QuoteRoute struct {
	Label     string  `json:"label"`
	AMMKey    string  `json:"ammKey"`
	Percent   float64 `json:"percent"`
	InAmount  string  `json:"inAmount"`
	OutAmount string  `json:"outAmount"`
	FeeAmount *string `json:"feeAmount,omitempty"`
	FeeMint   *string `json:"feeMint,omitempty"`
}

type QuoteWarning struct {
	Code                    string `json:"code"`
	Message                 string `json:"message"`
	RequiresAcknowledgement bool   `json:"requiresAcknowledgement"`
}

// QuoteAssessment compares an executable Jupiter quote with EXIT's pool-model
// estimate. The Jupiter quote is authoritative; the estimate is context only.
type QuoteAssessment struct {
	InputUSD          *float64       `json:"inputUsd"`       // input value at Jupiter USD prices
	OutputUSD         *float64       `json:"outputUsd"`      // quoted output value at Jupiter USD prices
	QuotedCostPct     *float64       `json:"quotedCostPct"`  // 1 - outputUsd/inputUsd (impact + fees + price-source spread)
	PriceImpactPct    *float64       `json:"priceImpactPct"` // Jupiter's reported impact, percent
	EngineCostPct     *float64       `json:"engineCostPct"`  // EXIT CPMM estimate for the same USD size
	DivergencePct     *float64       `json:"divergencePct"`  // quotedCostPct - engineCostPct (percentage points)
	RiskStatus        RiskStatus     `json:"riskStatus,omitempty"`
	Warnings          []QuoteWarning `json:"warnings"`
	RequiresAck       bool           `json:"requiresAcknowledgement"`
	PricesUnavailable bool           `json:"pricesUnavailable"`
}
