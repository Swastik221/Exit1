// Package config loads backend configuration from the environment.
//
// Secrets (API keys, credential paths) are only ever read from the
// environment or a local, gitignored .env file. They are never logged:
// use Summary() for a log-safe view.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

const (
	MintWrappedSOL = "So11111111111111111111111111111111111111112"
	MintUSDC       = domain.MintUSDC
)

type Config struct {
	Env      string // "development" | "production"
	HTTPAddr string
	DBPath   string

	CoinGeckoBaseURL     string
	CoinGeckoAPIKey      string // secret; empty => free GeckoTerminal API (development only)
	GeckoTerminalBaseURL string
	MarketRatePerMin     int // client-side request budget (0 = mode default: 25 public / 250 pro)

	JupiterBaseURL string
	JupiterAPIKey  string // secret (optional, depends on Jupiter tier)

	SolanaRPCURL string // may embed a provider key: treat as secret

	FCMCredentialsFile string // path to Firebase service-account JSON (secret file)

	DemoEnabled bool // POST /v1/demo/start (default: on in development, off in production)

	// Liquidity engine (M3)
	MonitorEnabled     bool
	PollInterval       time.Duration
	MonitorConcurrency int
	SnapshotRetention  time.Duration
	StaleAfter         time.Duration
	RiskElevated       [3]float64 // 5m, 15m, 1h withdrawal % thresholds
	RiskSignificant    [3]float64
	RiskCritical       [3]float64
	SafeExitMaxCostPct float64

	// Wallet authentication (M4)
	AuthRequired      bool
	AuthDomain        string
	AuthURI           string
	AuthChainID       string
	SessionTTL        time.Duration
	NonceTTL          time.Duration
	AuthRatePerMin    int
	TrustProxyHeaders bool

	// Execution quote safety margins (M4)
	JupiterPriceURL     string
	QuoteImpactWarnPct  float64
	QuoteImpactAckPct   float64
	QuoteCostAckPct     float64
	QuoteModelMarginPct float64

	DefaultExitMint    string // token users exit into (SOL by default)
	DefaultSlippageBps int
	QuoteTTL           time.Duration
}

// Load reads configuration from the environment. If envFile is non-empty and
// exists, KEY=VALUE pairs from it are applied first without overriding
// variables already set in the process environment.
func Load(envFile string) (Config, error) {
	if envFile != "" {
		if err := loadDotEnv(envFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("load %s: %w", envFile, err)
		}
	}

	c := Config{
		Env:                  get("EXIT_ENV", "development"),
		HTTPAddr:             get("EXIT_HTTP_ADDR", ":8080"),
		DBPath:               get("EXIT_DB_PATH", "./data/exit.db"),
		CoinGeckoBaseURL:     strings.TrimRight(get("COINGECKO_BASE_URL", "https://pro-api.coingecko.com/api/v3"), "/"),
		CoinGeckoAPIKey:      os.Getenv("COINGECKO_API_KEY"),
		GeckoTerminalBaseURL: strings.TrimRight(get("GECKOTERMINAL_BASE_URL", "https://api.geckoterminal.com/api/v2"), "/"),
		JupiterBaseURL:       strings.TrimRight(get("JUPITER_BASE_URL", "https://api.jup.ag/swap/v1"), "/"),
		JupiterAPIKey:        os.Getenv("JUPITER_API_KEY"),
		SolanaRPCURL:         get("SOLANA_RPC_URL", "https://api.mainnet-beta.solana.com"),
		FCMCredentialsFile:   os.Getenv("FCM_CREDENTIALS_FILE"),
		DefaultExitMint:      get("EXIT_DEFAULT_EXIT_MINT", MintUSDC),
	}

	var err error
	if c.DefaultSlippageBps, err = getInt("EXIT_DEFAULT_SLIPPAGE_BPS", 300); err != nil {
		return Config{}, err
	}
	if c.DefaultSlippageBps < 1 || c.DefaultSlippageBps > 5000 {
		return Config{}, fmt.Errorf("EXIT_DEFAULT_SLIPPAGE_BPS must be between 1 and 5000, got %d", c.DefaultSlippageBps)
	}
	if c.QuoteTTL, err = time.ParseDuration(get("EXIT_QUOTE_TTL", "60s")); err != nil {
		return Config{}, fmt.Errorf("EXIT_QUOTE_TTL: %w", err)
	}
	// The quote carries a transaction whose blockhash lives about 60-90s.
	if c.QuoteTTL < 10*time.Second || c.QuoteTTL > 90*time.Second {
		return Config{}, fmt.Errorf("EXIT_QUOTE_TTL must be between 10s and 90s (blockhash lifetime), got %s", c.QuoteTTL)
	}
	if c.Env != "development" && c.Env != "production" {
		return Config{}, fmt.Errorf("EXIT_ENV must be development or production, got %q", c.Env)
	}
	demoDefault := "true"
	if c.Env == "production" {
		demoDefault = "false"
	}
	if c.DemoEnabled, err = strconv.ParseBool(get("EXIT_DEMO_ENABLED", demoDefault)); err != nil {
		return Config{}, fmt.Errorf("EXIT_DEMO_ENABLED: %w", err)
	}
	if err := c.loadEngine(); err != nil {
		return Config{}, err
	}
	if err := c.loadSecurity(); err != nil {
		return Config{}, err
	}
	if c.Env == "production" && c.CoinGeckoAPIKey == "" {
		return Config{}, errors.New("COINGECKO_API_KEY is required in production")
	}
	return c, nil
}

// Summary returns a log-safe description of the configuration. Secret values
// are reported only as set/unset.
func (c Config) Summary() map[string]string {
	return map[string]string{
		"env":                  c.Env,
		"http_addr":            c.HTTPAddr,
		"db_path":              c.DBPath,
		"coingecko_base_url":   c.CoinGeckoBaseURL,
		"coingecko_api_key":    setOrUnset(c.CoinGeckoAPIKey),
		"jupiter_base_url":     c.JupiterBaseURL,
		"jupiter_api_key":      setOrUnset(c.JupiterAPIKey),
		"solana_rpc_url":       setOrUnset(c.SolanaRPCURL),
		"fcm_credentials_file": setOrUnset(c.FCMCredentialsFile),
		"default_exit_mint":    c.DefaultExitMint,
		"demo_enabled":         strconv.FormatBool(c.DemoEnabled),
		"market_mode":          c.MarketMode(),
		"monitor_enabled":      strconv.FormatBool(c.MonitorEnabled),
		"auth_required":        strconv.FormatBool(c.AuthRequired),
		"auth_domain":          c.AuthDomain,
		"session_ttl":          c.SessionTTL.String(),
		"poll_interval":        c.PollInterval.String(),
		"risk_thresholds":      fmt.Sprintf("elevated=%v significant=%v critical=%v", c.RiskElevated, c.RiskSignificant, c.RiskCritical),
	}
}

func setOrUnset(v string) string {
	if v == "" {
		return "unset"
	}
	return "set"
}

func get(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func getInt(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return n, nil
}

func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && strings.LastIndexByte(value, value[0]) > 0 {
			value = value[1:strings.LastIndexByte(value, value[0])]
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i]) // inline comment on an unquoted value
		}
		if _, exists := os.LookupEnv(key); !exists {
			os.Setenv(key, value)
		}
	}
	return s.Err()
}

// MarketMode reports which market data API is used.
func (c Config) MarketMode() string {
	if c.CoinGeckoAPIKey != "" {
		return "coingecko_pro"
	}
	return "geckoterminal_public"
}

func (c *Config) loadEngine() error {
	var err error
	if c.MonitorEnabled, err = strconv.ParseBool(get("EXIT_MONITOR_ENABLED", "true")); err != nil {
		return fmt.Errorf("EXIT_MONITOR_ENABLED: %w", err)
	}
	durations := []struct {
		key, def string
		dst      *time.Duration
		min      time.Duration
	}{
		{"EXIT_POLL_INTERVAL", "20s", &c.PollInterval, 10 * time.Second},
		{"EXIT_SNAPSHOT_RETENTION", "24h", &c.SnapshotRetention, 24 * time.Hour},
		{"EXIT_STALE_AFTER", "5m", &c.StaleAfter, time.Minute},
	}
	for _, d := range durations {
		if *d.dst, err = time.ParseDuration(get(d.key, d.def)); err != nil {
			return fmt.Errorf("%s: %w", d.key, err)
		}
		if *d.dst < d.min {
			return fmt.Errorf("%s must be at least %s", d.key, d.min)
		}
	}
	if c.MonitorConcurrency, err = getInt("EXIT_MONITOR_CONCURRENCY", 2); err != nil || c.MonitorConcurrency < 1 || c.MonitorConcurrency > 16 {
		return fmt.Errorf("EXIT_MONITOR_CONCURRENCY must be 1..16")
	}
	if c.MarketRatePerMin, err = getInt("COINGECKO_RATE_PER_MIN", 0); err != nil || c.MarketRatePerMin < 0 {
		return fmt.Errorf("COINGECKO_RATE_PER_MIN must be ≥ 0")
	}
	thresholds := []struct {
		key, def string
		dst      *[3]float64
	}{
		{"EXIT_RISK_ELEVATED", "10,15,20", &c.RiskElevated},
		{"EXIT_RISK_SIGNIFICANT", "20,30,40", &c.RiskSignificant},
		{"EXIT_RISK_CRITICAL", "35,50,65", &c.RiskCritical},
	}
	for _, t := range thresholds {
		parts := strings.Split(get(t.key, t.def), ",")
		if len(parts) != 3 {
			return fmt.Errorf("%s must be three comma-separated percentages (5m,15m,1h)", t.key)
		}
		for i, p := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil || v <= 0 || v > 100 {
				return fmt.Errorf("%s: invalid percentage %q", t.key, p)
			}
			t.dst[i] = v
		}
	}
	for i := 0; i < 3; i++ {
		if !(c.RiskElevated[i] < c.RiskSignificant[i] && c.RiskSignificant[i] < c.RiskCritical[i]) {
			return fmt.Errorf("risk thresholds must increase elevated < significant < critical for each window")
		}
	}
	v, err := strconv.ParseFloat(get("EXIT_SAFE_EXIT_MAX_COST_PCT", "2"), 64)
	if err != nil || v <= 0 || v >= 50 {
		return fmt.Errorf("EXIT_SAFE_EXIT_MAX_COST_PCT must be in (0, 50)")
	}
	c.SafeExitMaxCostPct = v
	return nil
}

func (c *Config) loadSecurity() error {
	var err error
	if c.AuthRequired, err = strconv.ParseBool(get("EXIT_AUTH_REQUIRED", "true")); err != nil {
		return fmt.Errorf("EXIT_AUTH_REQUIRED: %w", err)
	}
	c.AuthDomain = get("EXIT_AUTH_DOMAIN", "example.com")
	c.AuthURI = get("EXIT_AUTH_URI", "https://"+c.AuthDomain)
	c.AuthChainID = get("EXIT_AUTH_CHAIN_ID", "mainnet")
	if c.SessionTTL, err = time.ParseDuration(get("EXIT_SESSION_TTL", "12h")); err != nil || c.SessionTTL < 5*time.Minute || c.SessionTTL > 7*24*time.Hour {
		return fmt.Errorf("EXIT_SESSION_TTL must be between 5m and 168h")
	}
	if c.NonceTTL, err = time.ParseDuration(get("EXIT_NONCE_TTL", "5m")); err != nil || c.NonceTTL < 30*time.Second || c.NonceTTL > 15*time.Minute {
		return fmt.Errorf("EXIT_NONCE_TTL must be between 30s and 15m")
	}
	if c.AuthRatePerMin, err = getInt("EXIT_AUTH_RATE_PER_MIN", 20); err != nil || c.AuthRatePerMin < 1 {
		return fmt.Errorf("EXIT_AUTH_RATE_PER_MIN must be ≥ 1")
	}
	if c.TrustProxyHeaders, err = strconv.ParseBool(get("EXIT_TRUST_PROXY_HEADERS", "false")); err != nil {
		return fmt.Errorf("EXIT_TRUST_PROXY_HEADERS: %w", err)
	}
	if !strings.HasPrefix(c.AuthURI, "https://") && c.Env == "production" {
		return fmt.Errorf("EXIT_AUTH_URI must be https in production")
	}
	if c.Env == "production" {
		if !c.AuthRequired {
			return fmt.Errorf("EXIT_AUTH_REQUIRED=false is not allowed in production")
		}
		if c.AuthDomain == "example.com" {
			return fmt.Errorf("set EXIT_AUTH_DOMAIN to your real domain in production")
		}
	}

	c.JupiterPriceURL = strings.TrimRight(get("JUPITER_PRICE_URL", "https://api.jup.ag/price/v3"), "/")
	pcts := []struct {
		key, def string
		dst      *float64
	}{
		{"EXIT_QUOTE_IMPACT_WARN_PCT", "5", &c.QuoteImpactWarnPct},
		{"EXIT_QUOTE_IMPACT_ACK_PCT", "15", &c.QuoteImpactAckPct},
		{"EXIT_QUOTE_COST_ACK_PCT", "15", &c.QuoteCostAckPct},
		{"EXIT_QUOTE_MODEL_MARGIN_PCT", "2", &c.QuoteModelMarginPct},
	}
	for _, p := range pcts {
		v, err := strconv.ParseFloat(get(p.key, p.def), 64)
		if err != nil || v <= 0 || v > 100 {
			return fmt.Errorf("%s must be a percentage in (0, 100]", p.key)
		}
		*p.dst = v
	}
	if c.QuoteImpactWarnPct >= c.QuoteImpactAckPct {
		return fmt.Errorf("EXIT_QUOTE_IMPACT_WARN_PCT must be below EXIT_QUOTE_IMPACT_ACK_PCT")
	}
	return nil
}
