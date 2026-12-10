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
)

const (
	MintWrappedSOL = "So11111111111111111111111111111111111111112"
	MintUSDC       = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
)

type Config struct {
	Env      string // "development" | "production"
	HTTPAddr string
	DBPath   string

	CoinGeckoBaseURL string
	CoinGeckoAPIKey  string // secret

	JupiterBaseURL string
	JupiterAPIKey  string // secret (optional, depends on Jupiter tier)

	SolanaRPCURL string // may embed a provider key: treat as secret

	FCMCredentialsFile string // path to Firebase service-account JSON (secret file)

	DemoEnabled bool // POST /v1/demo/start (default: on in development, off in production)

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
		Env:                get("EXIT_ENV", "development"),
		HTTPAddr:           get("EXIT_HTTP_ADDR", ":8080"),
		DBPath:             get("EXIT_DB_PATH", "./data/exit.db"),
		CoinGeckoBaseURL:   strings.TrimRight(get("COINGECKO_BASE_URL", "https://pro-api.coingecko.com/api/v3"), "/"),
		CoinGeckoAPIKey:    os.Getenv("COINGECKO_API_KEY"),
		JupiterBaseURL:     strings.TrimRight(get("JUPITER_BASE_URL", "https://api.jup.ag/swap/v1"), "/"),
		JupiterAPIKey:      os.Getenv("JUPITER_API_KEY"),
		SolanaRPCURL:       get("SOLANA_RPC_URL", "https://api.mainnet-beta.solana.com"),
		FCMCredentialsFile: os.Getenv("FCM_CREDENTIALS_FILE"),
		DefaultExitMint:    get("EXIT_DEFAULT_EXIT_MINT", MintWrappedSOL),
	}

	var err error
	if c.DefaultSlippageBps, err = getInt("EXIT_DEFAULT_SLIPPAGE_BPS", 300); err != nil {
		return Config{}, err
	}
	if c.DefaultSlippageBps < 1 || c.DefaultSlippageBps > 5000 {
		return Config{}, fmt.Errorf("EXIT_DEFAULT_SLIPPAGE_BPS must be between 1 and 5000, got %d", c.DefaultSlippageBps)
	}
	if c.QuoteTTL, err = time.ParseDuration(get("EXIT_QUOTE_TTL", "30s")); err != nil {
		return Config{}, fmt.Errorf("EXIT_QUOTE_TTL: %w", err)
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
