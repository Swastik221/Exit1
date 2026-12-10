package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("EXIT_ENV", "")
	t.Setenv("COINGECKO_API_KEY", "")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":8080" || c.DefaultExitMint != MintWrappedSOL || c.DefaultSlippageBps != 300 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestProductionRequiresCoinGeckoKey(t *testing.T) {
	t.Setenv("EXIT_ENV", "production")
	t.Setenv("COINGECKO_API_KEY", "")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error when COINGECKO_API_KEY is missing in production")
	}
}

func TestSummaryNeverContainsSecrets(t *testing.T) {
	t.Setenv("COINGECKO_API_KEY", "super-secret-value")
	t.Setenv("JUPITER_API_KEY", "another-secret")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range c.Summary() {
		if v == "super-secret-value" || v == "another-secret" {
			t.Fatalf("summary leaked secret in %q", k)
		}
	}
	if c.Summary()["coingecko_api_key"] != "set" {
		t.Fatal("expected coingecko_api_key to be reported as set")
	}
}

func TestDotEnvDoesNotOverrideProcessEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("EXIT_HTTP_ADDR=:9999\n# comment\nEXIT_DB_PATH=\"/tmp/x.db\"\nEXIT_ENV=development   # inline comment\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXIT_HTTP_ADDR", ":7777")
	t.Setenv("EXIT_DB_PATH", "")
	os.Unsetenv("EXIT_DB_PATH")
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTPAddr != ":7777" {
		t.Fatalf("process env should win, got %s", c.HTTPAddr)
	}
	if c.DBPath != "/tmp/x.db" {
		t.Fatalf("expected value from .env, got %s", c.DBPath)
	}
}

func TestInvalidSlippage(t *testing.T) {
	t.Setenv("EXIT_DEFAULT_SLIPPAGE_BPS", "0")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error for slippage 0")
	}
}
