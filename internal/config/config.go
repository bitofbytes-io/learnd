package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // The Alpine image has no zoneinfo; embed it for APP_TIMEZONE.

	"github.com/drywaters/learnd/internal/model"
)

// Config holds all application configuration
type Config struct {
	Port                    string
	DatabaseURL             string
	APIToken                string
	GeminiAPIKey            string
	GeminiModel             string
	YouTubeAPIKey           string
	YouTubeBackfillInterval time.Duration
	LogLevel                string
	MetricsAddr             string
	SecureCookies           bool
	// Location decides which calendar day an entry falls on in reports.
	Location *time.Location
}

func (c *Config) YouTubeBackfill(summaryEnabled bool) model.YouTubeBackfill {
	return model.YouTubeBackfill{YouTube: c.YouTubeAPIKey != "", Gemini: summaryEnabled, Interval: c.YouTubeBackfillInterval}
}

// Load reads configuration from environment variables.
// Supports _FILE suffix pattern for reading secrets from files (Docker Swarm style).
// Also supports fallback to default file paths in /run/secrets/ for Docker Swarm secrets.
func Load() (*Config, error) {
	var err error
	cfg := &Config{}

	if cfg.Port, err = getEnv("PORT", "4500"); err != nil {
		return nil, err
	}
	if cfg.DatabaseURL, err = getEnvOrFile("DATABASE_URL", "/run/secrets/learnd_database_url"); err != nil {
		return nil, err
	}
	if cfg.APIToken, err = getEnvOrFile("API_TOKEN", "/run/secrets/learnd_api_token"); err != nil {
		return nil, err
	}
	if cfg.GeminiAPIKey, err = getEnvOrFile("GEMINI_API_KEY", "/run/secrets/learnd_gemini_api_key"); err != nil {
		return nil, err
	}
	if cfg.GeminiModel, err = getEnv("GEMINI_MODEL", ""); err != nil {
		return nil, err
	}
	if cfg.YouTubeAPIKey, err = getEnvOrFile("YOUTUBE_API_KEY", "/run/secrets/learnd_youtube_api_key"); err != nil {
		return nil, err
	}
	interval, err := getEnv("YOUTUBE_BACKFILL_INTERVAL", model.MinBackfillInterval.String())
	if err != nil {
		return nil, err
	}
	if cfg.YouTubeBackfillInterval, err = time.ParseDuration(interval); err != nil || cfg.YouTubeBackfillInterval < model.MinBackfillInterval {
		return nil, fmt.Errorf("YOUTUBE_BACKFILL_INTERVAL must be a duration of at least %s", model.MinBackfillInterval)
	}
	if cfg.LogLevel, err = getEnv("LOG_LEVEL", "info"); err != nil {
		return nil, err
	}
	// METRICS_ADDR=off disables the internal Prometheus listener.
	if cfg.MetricsAddr, err = getEnv("METRICS_ADDR", ":9464"); err != nil {
		return nil, err
	}
	if cfg.MetricsAddr, err = validateMetricsAddr(cfg.MetricsAddr); err != nil {
		return nil, err
	}

	// Secure cookies enabled by default (production), set SECURE_COOKIES=false for local dev
	secureCookiesStr, err := getEnv("SECURE_COOKIES", "true")
	if err != nil {
		return nil, err
	}
	cfg.SecureCookies = secureCookiesStr != "false"

	timezone, err := getEnv("APP_TIMEZONE", "America/New_York")
	if err != nil {
		return nil, err
	}
	// A blank value would load UTC; treat it as unset.
	if timezone = strings.TrimSpace(timezone); timezone == "" {
		timezone = "America/New_York"
	}
	// Go loads "Local" as the host zone, but PostgreSQL, which buckets report
	// weeks and days by this name, reads it as its own session zone.
	if strings.EqualFold(timezone, "Local") {
		return nil, fmt.Errorf("APP_TIMEZONE must be an IANA time zone, got %q", timezone)
	}
	if cfg.Location, err = time.LoadLocation(timezone); err != nil {
		return nil, fmt.Errorf("APP_TIMEZONE must be an IANA time zone, got %q: %w", timezone, err)
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	if cfg.APIToken == "" {
		return nil, fmt.Errorf("API_TOKEN is required")
	}

	return cfg, nil
}

// getEnv checks for FOO_FILE env var first, reads from file if exists,
// otherwise falls back to FOO env var, then to the default value.
// Returns an error if _FILE is set but the file cannot be read.
func getEnv(key, defaultVal string) (string, error) {
	// Check for _FILE variant first (Docker Swarm secrets pattern)
	if filePath := os.Getenv(key + "_FILE"); filePath != "" {
		data, err := os.ReadFile(filePath) // #nosec G304 G703 -- path is trusted operator configuration, never request input.
		if err != nil {
			return "", fmt.Errorf("failed to read %s_FILE (%s): %w", key, filePath, err)
		}
		return strings.TrimSpace(string(data)), nil
	}

	if val := os.Getenv(key); val != "" {
		return val, nil
	}

	return defaultVal, nil
}

// getEnvOrFile checks for the environment variable, then _FILE variant, then falls back to a default file path.
// This supports Docker Swarm secrets which are mounted at /run/secrets/.
// Returns an error only if _FILE is explicitly set but the file cannot be read.
// Returns empty string (no error) if the default path doesn't exist, allowing validation to catch missing required values.
func getEnvOrFile(key, defaultPath string) (string, error) {
	// First check for direct environment variable
	if value := os.Getenv(key); value != "" {
		return value, nil
	}

	// Check for _FILE environment variable
	fileKey := key + "_FILE"
	if path := os.Getenv(fileKey); path != "" {
		return readSecret(path, fileKey)
	}

	// Fall back to default path if provided
	if defaultPath != "" {
		return readSecret(defaultPath, key)
	}

	return "", nil
}

// readSecret reads a secret from the given file path.
// Returns empty string (no error) if the file doesn't exist, allowing validation to catch missing required values.
// Returns an error if the file exists but cannot be read, or if it's empty.
func readSecret(path, name string) (string, error) {
	contents, err := os.ReadFile(path) // #nosec G304 G703 -- secret paths come only from operator configuration or built-in defaults.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("config: reading %s (%s): %w", name, path, err)
	}

	value := strings.TrimSpace(string(contents))
	if value == "" {
		return "", fmt.Errorf("config: %s (%s) is empty", name, path)
	}
	return value, nil
}
