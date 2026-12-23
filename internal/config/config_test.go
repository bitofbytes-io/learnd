package config

import (
	"strings"
	"testing"
)

func TestLoadAppTimezone(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example.invalid/learnd")
	t.Setenv("API_TOKEN", "test-token")
	t.Setenv("APP_TIMEZONE_FILE", "")

	for _, tt := range []struct{ zone, want string }{
		{"", "America/New_York"},
		{"   ", "America/New_York"},
		{" Europe/London ", "Europe/London"},
		{"Mars/Olympus_Mons", ""},
		{"Local", ""},
	} {
		t.Run(tt.zone, func(t *testing.T) {
			t.Setenv("APP_TIMEZONE", tt.zone)
			cfg, err := Load()
			if tt.want == "" {
				if err == nil || !strings.Contains(err.Error(), "APP_TIMEZONE") {
					t.Fatalf("Load() error = %v, want APP_TIMEZONE error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Location.String(); got != tt.want {
				t.Fatalf("Location = %q, want %q", got, tt.want)
			}
		})
	}
}
