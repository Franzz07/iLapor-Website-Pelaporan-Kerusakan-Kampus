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
