package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds the runtime configuration for API and Worker processes.
// Secret fields must never be logged or included in SafeSummary.
type Config struct {
	AppEnv string

	// HTTP API settings
	HTTPAddr          string
	HTTPReadTimeout   time.Duration
	HTTPWriteTimeout  time.Duration
	HTTPIdleTimeout   time.Duration
	ProxyTimeout      time.Duration
	PublicOrigins     []string
	TrustedProxyCIDRs []string

	// Database settings (secret)
	DatabaseURL string

	// Session & Cookie settings
	SessionTTL   time.Duration
	CookieSecure bool

	// Shared storage settings
	UploadDir           string
	UploadMaxBytes      int64
	UploadVideoMaxBytes int64
	UploadMaxFiles      int

	// Worker settings
	WorkerHealthAddr        string
	WorkerRoles             []string
	WorkerAIConcurrency     int
	WorkerHeartbeatInterval time.Duration
	JobReaperInterval       time.Duration

	// External integration flags & AI job runner settings
	AIProvider                      string
	AITimeout                       time.Duration
	AIMaxAttempts                   int
	AIRetryBase                     time.Duration
	AIRetryMax                      time.Duration
	AIJobLease                      time.Duration
	AIPollInterval                  time.Duration
	GeminiAPIKey                    string
	GeminiModel                     string
	TelegramEnabled                 bool
	TelegramBotToken                string
	TelegramPollTimeout             time.Duration
	TelegramLinkCodeTTL             time.Duration
	TelegramClassroomGroupInviteURL string
	TelegramInfraGroupInviteURL     string

	// SLA 24/7 calendar policy durations (configurable via env for demo)
	SLAScanInterval time.Duration
	SLAManualReview time.Duration
	SLAP5Response   time.Duration
	SLAP5Resolution time.Duration
	SLAP4Response   time.Duration
	SLAP4Resolution time.Duration
	SLAP3Response   time.Duration
	SLAP3Resolution time.Duration
	SLAP2Response   time.Duration
	SLAP2Resolution time.Duration
	SLAP1Response   time.Duration
	SLAP1Resolution time.Duration
}

// Load reads environment variables, applies defaults suitable for local/container execution,
// and validates constraints without exposing any secret values.
func Load() (Config, error) {
	return LoadFromLookup(os.LookupEnv)
}

// LookupFunc matches os.LookupEnv for deterministic testing.
type LookupFunc func(key string) (string, bool)

// LoadFromLookup constructs and validates Config using the provided lookup function.
func LoadFromLookup(lookup LookupFunc) (Config, error) {
	getStr := func(key, def string) string {
		if v, ok := lookup(key); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return def
	}

	var errs []error

	getDur := func(key string, def time.Duration) time.Duration {
		raw, ok := lookup(key)
		if !ok || strings.TrimSpace(raw) == "" {
			return def
		}
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("invalid duration for %s", key))
			return def
		}
		return d
	}

	getInt := func(key string, def int) int {
		raw, ok := lookup(key)
		if !ok || strings.TrimSpace(raw) == "" {
			return def
		}
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("invalid positive integer for %s", key))
			return def
		}
		return n
	}

	getInt64 := func(key string, def int64) int64 {
		raw, ok := lookup(key)
		if !ok || strings.TrimSpace(raw) == "" {
			return def
		}
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("invalid positive integer for %s", key))
			return def
		}
		return n
	}

	proxyTimeoutMs := getInt64("API_PROXY_TIMEOUT_MS", 60000)

	cfg := Config{
		AppEnv:                          getStr("APP_ENV", "development"),
		HTTPAddr:                        getStr("HTTP_ADDR", ":8080"),
		HTTPReadTimeout:                 getDur("HTTP_READ_TIMEOUT", 45*time.Second),
		HTTPWriteTimeout:                getDur("HTTP_WRITE_TIMEOUT", 45*time.Second),
		HTTPIdleTimeout:                 getDur("HTTP_IDLE_TIMEOUT", 120*time.Second),
		ProxyTimeout:                    time.Duration(proxyTimeoutMs) * time.Millisecond,
		PublicOrigins:                   splitCSV(getStr("APP_PUBLIC_ORIGINS", "http://localhost:3000")),
		TrustedProxyCIDRs:               splitCSV(getStr("TRUSTED_PROXY_CIDRS", "127.0.0.1/32,::1/128,172.16.0.0/12")),
		DatabaseURL:                     getStr("DATABASE_URL", ""),
		SessionTTL:                      getDur("SESSION_TTL", 24*time.Hour),
		CookieSecure:                    strings.EqualFold(getStr("COOKIE_SECURE", "false"), "true"),
		UploadDir:                       getStr("UPLOAD_DIR", "/data/uploads"),
		UploadMaxBytes:                  getInt64("UPLOAD_MAX_BYTES", 5*1024*1024),
		UploadVideoMaxBytes:             getInt64("UPLOAD_MAX_VIDEO_BYTES", 25*1024*1024),
		UploadMaxFiles:                  getInt("UPLOAD_MAX_FILES", 5),
		WorkerHealthAddr:                getStr("WORKER_HEALTH_ADDR", "127.0.0.1:8081"),
		WorkerRoles:                     splitCSV(getStr("WORKER_ROLES", "ai,outbox,sla,reaper,telegram")),
		WorkerAIConcurrency:             getInt("WORKER_AI_CONCURRENCY", 2),
		WorkerHeartbeatInterval:         getDur("WORKER_HEARTBEAT_INTERVAL", 10*time.Second),
		JobReaperInterval:               getDur("JOB_REAPER_INTERVAL", 30*time.Second),
		AIProvider:                      strings.ToLower(getStr("AI_PROVIDER", "mock")),
		AITimeout:                       getDur("AI_TIMEOUT", 30*time.Second),
		AIMaxAttempts:                   getInt("AI_MAX_ATTEMPTS", 3),
		AIRetryBase:                     getDur("AI_RETRY_BASE", 10*time.Second),
		AIRetryMax:                      getDur("AI_RETRY_MAX", 120*time.Second),
		AIJobLease:                      getDur("AI_JOB_LEASE", 90*time.Second),
		AIPollInterval:                  getDur("AI_POLL_INTERVAL", 2*time.Second),
		GeminiAPIKey:                    getStr("GEMINI_API_KEY", ""),
		GeminiModel:                     getStr("GEMINI_MODEL", "gemini-3.8-flash"),
		TelegramEnabled:                 strings.EqualFold(getStr("TELEGRAM_ENABLED", "false"), "true"),
		TelegramBotToken:                getStr("TELEGRAM_BOT_TOKEN", ""),
		TelegramPollTimeout:             getDur("TELEGRAM_POLL_TIMEOUT", 30*time.Second),
		TelegramLinkCodeTTL:             getDur("TELEGRAM_LINK_CODE_TTL", 24*time.Hour),
		TelegramClassroomGroupInviteURL: getStr("TELEGRAM_CLASSROOM_GROUP_INVITE_URL", ""),
		TelegramInfraGroupInviteURL:     getStr("TELEGRAM_INFRA_GROUP_INVITE_URL", ""),
		SLAScanInterval:                 getDur("SLA_SCAN_INTERVAL", 30*time.Second),
		SLAManualReview:                 getDur("SLA_MANUAL_REVIEW", 15*time.Minute),
		SLAP5Response:                   getDur("SLA_P5_RESPONSE", 15*time.Minute),
		SLAP5Resolution:                 getDur("SLA_P5_RESOLUTION", 24*time.Hour),
		SLAP4Response:                   getDur("SLA_P4_RESPONSE", 1*time.Hour),
		SLAP4Resolution:                 getDur("SLA_P4_RESOLUTION", 48*time.Hour),
		SLAP3Response:                   getDur("SLA_P3_RESPONSE", 4*time.Hour),
		SLAP3Resolution:                 getDur("SLA_P3_RESOLUTION", 72*time.Hour),
		SLAP2Response:                   getDur("SLA_P2_RESPONSE", 12*time.Hour),
		SLAP2Resolution:                 getDur("SLA_P2_RESOLUTION", 120*time.Hour),
		SLAP1Response:                   getDur("SLA_P1_RESPONSE", 12*time.Hour),
		SLAP1Resolution:                 getDur("SLA_P1_RESOLUTION", 120*time.Hour),
	}

	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if cfg.UploadDir == "" {
		errs = append(errs, errors.New("UPLOAD_DIR is required"))
	}
	if cfg.ProxyTimeout <= cfg.HTTPWriteTimeout {
		errs = append(errs, fmt.Errorf("API_PROXY_TIMEOUT_MS (%s) must be greater than HTTP_WRITE_TIMEOUT (%s)", cfg.ProxyTimeout, cfg.HTTPWriteTimeout))
	}
	if isProductionEnv(cfg.AppEnv) && !cfg.CookieSecure {
		errs = append(errs, errors.New("COOKIE_SECURE must be true when APP_ENV is production"))
	}
	for _, cidr := range cfg.TrustedProxyCIDRs {
		if err := validateCIDROrIP(cidr); err != nil {
			errs = append(errs, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q: %w", cidr, err))
		}
	}

	validRoles := map[string]bool{
		"ai":       true,
		"outbox":   true,
		"sla":      true,
		"reaper":   true,
		"telegram": true,
	}
	for _, r := range cfg.WorkerRoles {
		if !validRoles[r] {
			errs = append(errs, fmt.Errorf("unknown worker role %q in WORKER_ROLES", r))
		}
	}
	if cfg.AIProvider != "mock" && cfg.AIProvider != "gemini" {
		errs = append(errs, fmt.Errorf("unsupported AI_PROVIDER %q (must be mock or gemini)", cfg.AIProvider))
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// SafeSummary returns non-sensitive configuration attributes safe for structured startup logs.
func (c Config) SafeSummary() map[string]any {
	return map[string]any{
		"app_env":                c.AppEnv,
		"http_addr":              c.HTTPAddr,
		"http_read_timeout":      c.HTTPReadTimeout.String(),
		"http_write_timeout":     c.HTTPWriteTimeout.String(),
		"proxy_timeout":          c.ProxyTimeout.String(),
		"trusted_proxy_cidrs":    c.TrustedProxyCIDRs,
		"session_ttl":            c.SessionTTL.String(),
		"cookie_secure":          c.CookieSecure,
		"upload_dir":             c.UploadDir,
		"upload_max_bytes":       c.UploadMaxBytes,
		"upload_max_video_bytes": c.UploadVideoMaxBytes,
		"upload_max_files":       c.UploadMaxFiles,
		"worker_health_addr":     c.WorkerHealthAddr,
		"worker_roles":           c.WorkerRoles,
		"ai_provider":            c.AIProvider,
		"gemini_model":           c.GeminiModel,
		"gemini_api_key_set":     c.GeminiAPIKey != "",
		"telegram_enabled":       c.TelegramEnabled,
		"telegram_token_set":     c.TelegramBotToken != "",
		"telegram_poll_timeout":  c.TelegramPollTimeout.String(),
		"sla_scan_interval":      c.SLAScanInterval.String(),
		"database_configured":    c.DatabaseURL != "",
	}
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isProductionEnv(env string) bool {
	norm := strings.ToLower(strings.TrimSpace(env))
	return norm == "production" || norm == "prod"
}

func validateCIDROrIP(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("empty CIDR or IP")
	}
	if strings.Contains(trimmed, "/") {
		_, _, err := net.ParseCIDR(trimmed)
		return err
	}
	if ip := net.ParseIP(trimmed); ip == nil {
		return errors.New("not a valid IP address")
	}
	return nil
}
