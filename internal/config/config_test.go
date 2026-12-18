package config

import (
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	cfg, err := FromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MySQLDSN != "" || cfg.RedisAddr != "" {
		t.Fatal("default must be stateless")
	}
	for key, value := range map[string]string{"GOMUSIC_ADDR": "bad", "GOMUSIC_CONCURRENCY": "0", "GOMUSIC_MAX_SONGS": "10001", "REDIS_DB": "-1", "GOMUSIC_REQUEST_TIMEOUT": "-2s", "GOMUSIC_STATS_COOKIE_SECURE": "invalid"} {
		if _, err := FromEnv(func(k string) string {
			if k == key {
				return value
			}
			return ""
		}); err == nil {
			t.Errorf("accepted invalid %s", key)
		}
	}
	cfg, err = FromEnv(func(k string) string {
		return map[string]string{"MYSQL_DSN": "example", "GOMUSIC_DISABLE_DB": "1", "REDIS_ADDR": "localhost:123", "GOMUSIC_DISABLE_REDIS": "1"}[k]
	})
	if err != nil || cfg.MySQLDSN != "" || cfg.RedisAddr != "" {
		t.Fatal("legacy disable flags were ignored")
	}
	cfg, err = FromEnv(func(k string) string {
		return map[string]string{"GOMUSIC_STATS_TOKEN": " local-test-token ", "GOMUSIC_STATS_COOKIE_SECURE": "true"}[k]
	})
	if err != nil || cfg.StatsToken != "local-test-token" || !cfg.StatsCookieSecure {
		t.Fatal("statistics configuration was not loaded")
	}
}

func TestResolveCacheTTL(t *testing.T) {
	// Default must be 10m.
	cfg, err := FromEnv(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ResolveCacheTTL != 10*time.Minute {
		t.Fatalf("expected default ResolveCacheTTL 10m, got %v", cfg.ResolveCacheTTL)
	}

	// Valid positive and explicit disable values.
	for raw, want := range map[string]time.Duration{
		"0":    0,
		"0s":   0,
		" 2m ": 2 * time.Minute,
		"30s":  30 * time.Second,
	} {
		cfg, err := FromEnv(func(k string) string {
			if k == "GOMUSIC_RESOLVE_CACHE_TTL" {
				return raw
			}
			return ""
		})
		if err != nil {
			t.Fatalf("unexpected error for %q: %v", raw, err)
		}
		if cfg.ResolveCacheTTL != want {
			t.Fatalf("for %q: got %v, want %v", raw, cfg.ResolveCacheTTL, want)
		}
	}

	// Negative and malformed values must be rejected.
	for _, raw := range []string{"-1s", "-10m", "bad", "10"} {
		if _, err := FromEnv(func(k string) string {
			if k == "GOMUSIC_RESOLVE_CACHE_TTL" {
				return raw
			}
			return ""
		}); err == nil {
			t.Fatalf("expected error for invalid GOMUSIC_RESOLVE_CACHE_TTL=%q", raw)
		}
	}
}
