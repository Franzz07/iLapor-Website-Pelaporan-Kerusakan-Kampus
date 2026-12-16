package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadFromLookup(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
		check   func(t *testing.T, cfg Config)
	}{
		{
			name: "valid defaults with database url",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@postgres:5432/ilapor?sslmode=disable",
			},
			check: func(t *testing.T, cfg Config) {
				if cfg.HTTPAddr != ":8080" {
					t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
				}
				if cfg.HTTPWriteTimeout != 45*time.Second {
					t.Errorf("HTTPWriteTimeout = %s, want 45s", cfg.HTTPWriteTimeout)
				}
				if cfg.ProxyTimeout != 60*time.Second {
					t.Errorf("ProxyTimeout = %s, want 60s", cfg.ProxyTimeout)
				}
				if cfg.UploadDir != "/data/uploads" {
					t.Errorf("UploadDir = %q, want /data/uploads", cfg.UploadDir)
				}
				if cfg.AIProvider != "mock" {
					t.Errorf("AIProvider = %q, want mock", cfg.AIProvider)
				}
				if cfg.GeminiModel != "gemini-3.8-flash" {
					t.Errorf("GeminiModel = %q, want gemini-3.8-flash", cfg.GeminiModel)
				}
				if cfg.SLAScanInterval != 30*time.Second {
					t.Errorf("SLAScanInterval = %s, want 30s", cfg.SLAScanInterval)
				}
				if cfg.SLAP5Response != 15*time.Minute || cfg.SLAP5Resolution != 24*time.Hour {
					t.Errorf("P5 SLA defaults = %s/%s, want 15m/24h", cfg.SLAP5Response, cfg.SLAP5Resolution)
				}
				if cfg.SLAP4Response != 1*time.Hour || cfg.SLAP4Resolution != 48*time.Hour {
					t.Errorf("P4 SLA defaults = %s/%s, want 1h/48h", cfg.SLAP4Response, cfg.SLAP4Resolution)
				}
				if cfg.SLAP3Response != 4*time.Hour || cfg.SLAP3Resolution != 72*time.Hour {
					t.Errorf("P3 SLA defaults = %s/%s, want 4h/72h", cfg.SLAP3Response, cfg.SLAP3Resolution)
				}
				if cfg.SLAP2Response != 12*time.Hour || cfg.SLAP2Resolution != 120*time.Hour {
					t.Errorf("P2 SLA defaults = %s/%s, want 12h/120h", cfg.SLAP2Response, cfg.SLAP2Resolution)
				}
				if cfg.SLAP1Response != 12*time.Hour || cfg.SLAP1Resolution != 120*time.Hour {
					t.Errorf("P1 SLA defaults = %s/%s, want 12h/120h", cfg.SLAP1Response, cfg.SLAP1Resolution)
				}
				if cfg.SLAManualReview != 15*time.Minute {
					t.Errorf("SLAManualReview = %s, want 15m", cfg.SLAManualReview)
				}
				if summary := cfg.SafeSummary(); summary["sla_scan_interval"] != "30s" {
					t.Errorf("SafeSummary sla_scan_interval = %v, want 30s", summary["sla_scan_interval"])
				}
			},
		},
		{
			name:    "missing DATABASE_URL fails fast",
			env:     map[string]string{},
			wantErr: "DATABASE_URL is required",
		},
		{
			name: "proxy timeout not greater than write timeout fails",
			env: map[string]string{
				"DATABASE_URL":         "postgres://user:pass@postgres:5432/ilapor",
				"HTTP_WRITE_TIMEOUT":   "60s",
				"API_PROXY_TIMEOUT_MS": "60000",
			},
			wantErr: "API_PROXY_TIMEOUT_MS",
		},
		{
			name: "unknown worker role fails",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@postgres:5432/ilapor",
				"WORKER_ROLES": "ai,invalid_role",
			},
			wantErr: "unknown worker role",
		},
		{
			name: "production with COOKIE_SECURE=false fails fast",
			env: map[string]string{
				"APP_ENV":       "production",
				"COOKIE_SECURE": "false",
				"DATABASE_URL":  "postgres://user:pass@postgres:5432/ilapor",
			},
			wantErr: "COOKIE_SECURE must be true when APP_ENV is production",
		},
		{
			name: "production with COOKIE_SECURE=true succeeds",
			env: map[string]string{
				"APP_ENV":       "production",
				"COOKIE_SECURE": "true",
				"DATABASE_URL":  "postgres://user:pass@postgres:5432/ilapor",
			},
			check: func(t *testing.T, cfg Config) {
				if !cfg.CookieSecure {
					t.Error("expected CookieSecure=true in production")
				}
			},
		},
		{
			name: "invalid TRUSTED_PROXY_CIDRS fails fast",
			env: map[string]string{
				"DATABASE_URL":        "postgres://user:pass@postgres:5432/ilapor",
				"TRUSTED_PROXY_CIDRS": "127.0.0.1/32,not-a-cidr",
			},
			wantErr: "invalid TRUSTED_PROXY_CIDRS",
		},
		{
			name: "gemini provider without api key loads safely without crashing worker",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@postgres:5432/ilapor",
				"AI_PROVIDER":  "GEMINI",
				"GEMINI_MODEL": "gemini-2.5-flash",
			},
			check: func(t *testing.T, cfg Config) {
				if cfg.AIProvider != "gemini" {
					t.Errorf("AIProvider = %q, want gemini", cfg.AIProvider)
				}
				if cfg.GeminiModel != "gemini-2.5-flash" {
					t.Errorf("GeminiModel = %q, want gemini-2.5-flash", cfg.GeminiModel)
				}
				if cfg.GeminiAPIKey != "" {
					t.Errorf("expected empty GeminiAPIKey, got non-empty")
				}
				summary := cfg.SafeSummary()
				if summary["gemini_api_key_set"] != false {
					t.Errorf("expected gemini_api_key_set=false, got %v", summary["gemini_api_key_set"])
				}
				if _, leaked := summary["gemini_api_key"]; leaked {
					t.Error("SafeSummary must never expose raw gemini_api_key")
				}
			},
		},
		{
			name: "gemini api key never leaked in SafeSummary",
			env: map[string]string{
				"DATABASE_URL":   "postgres://user:pass@postgres:5432/ilapor",
				"AI_PROVIDER":    "gemini",
				"GEMINI_API_KEY": "AIzaSyDummySecretValueForUnitTestOnly",
			},
			check: func(t *testing.T, cfg Config) {
				summary := cfg.SafeSummary()
				if summary["gemini_api_key_set"] != true {
					t.Errorf("expected gemini_api_key_set=true, got %v", summary["gemini_api_key_set"])
				}
				for k, v := range summary {
					if s, ok := v.(string); ok && strings.Contains(s, "AIzaSyDummySecretValueForUnitTestOnly") {
						t.Fatalf("SafeSummary leaked GEMINI_API_KEY in key %q", k)
					}
				}
			},
		},
		{
			name: "unsupported AI_PROVIDER fails fast",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@postgres:5432/ilapor",
				"AI_PROVIDER":  "openai",
			},
			wantErr: "unsupported AI_PROVIDER",
		},
		{
			name: "non-positive SLA_SCAN_INTERVAL fails fast",
			env: map[string]string{
				"DATABASE_URL":      "postgres://user:pass@postgres:5432/ilapor",
				"SLA_SCAN_INTERVAL": "0s",
			},
			wantErr: "SLA_SCAN_INTERVAL",
		},
		{
			name: "telegram enabled without token loads safely and never leaks token in SafeSummary",
			env: map[string]string{
				"DATABASE_URL":           "postgres://user:pass@postgres:5432/ilapor",
				"TELEGRAM_ENABLED":       "true",
				"TELEGRAM_POLL_TIMEOUT":  "25s",
				"TELEGRAM_LINK_CODE_TTL": "12h",
			},
			check: func(t *testing.T, cfg Config) {
				if !cfg.TelegramEnabled {
					t.Error("expected TelegramEnabled=true")
				}
				if cfg.TelegramBotToken != "" {
					t.Error("expected empty TelegramBotToken")
				}
				if cfg.TelegramPollTimeout != 25*time.Second {
					t.Errorf("TelegramPollTimeout = %s, want 25s", cfg.TelegramPollTimeout)
				}
				if cfg.TelegramLinkCodeTTL != 12*time.Hour {
					t.Errorf("TelegramLinkCodeTTL = %s, want 12h", cfg.TelegramLinkCodeTTL)
				}
				summary := cfg.SafeSummary()
				if summary["telegram_token_set"] != false {
					t.Errorf("expected telegram_token_set=false, got %v", summary["telegram_token_set"])
				}
			},
		},
		{
			name: "telegram bot token never leaked in SafeSummary",
			env: map[string]string{
				"DATABASE_URL":       "postgres://user:pass@postgres:5432/ilapor",
				"TELEGRAM_ENABLED":   "true",
				"TELEGRAM_BOT_TOKEN": "123456789:DummyTelegramBotSecretForUnitTest",
			},
			check: func(t *testing.T, cfg Config) {
				summary := cfg.SafeSummary()
				if summary["telegram_token_set"] != true {
					t.Errorf("expected telegram_token_set=true, got %v", summary["telegram_token_set"])
				}
				if _, exists := summary["telegram_bot_token"]; exists {
					t.Fatal("SafeSummary must never expose telegram_bot_token key")
				}
				for k, v := range summary {
					if s, ok := v.(string); ok && strings.Contains(s, "DummyTelegramBotSecretForUnitTest") {
						t.Fatalf("SafeSummary leaked TELEGRAM_BOT_TOKEN in key %q", k)
					}
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(k string) (string, bool) {
				v, ok := tt.env[k]
				return v, ok
			}
			cfg, err := LoadFromLookup(lookup)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("LoadFromLookup() error = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadFromLookup() unexpected error: %v", err)
			}
			if tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}
