package logging

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

var sensitiveKeys = map[string]bool{
	"password":           true,
	"secret":             true,
	"session_secret":     true,
	"token":              true,
	"telegram_bot_token": true,
	"api_key":            true,
	"gemini_api_key":     true,
	"database_url":       true,
	"authorization":      true,
	"cookie":             true,
	"set-cookie":         true,
}

// New creates a structured JSON logger that automatically redacts sensitive attribute keys.
func New(service string, w io.Writer) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	opts := &slog.HandlerOptions{
		Level: slog.LevelInfo,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			return redactAttr(a)
		},
	}
	handler := slog.NewJSONHandler(w, opts)
	return slog.New(handler).With(slog.String("service", service))
}

func redactAttr(a slog.Attr) slog.Attr {
	keyLower := strings.ToLower(a.Key)
	if sensitiveKeys[keyLower] ||
		strings.Contains(keyLower, "password") ||
		strings.Contains(keyLower, "secret") ||
		strings.Contains(keyLower, "token") ||
		strings.Contains(keyLower, "api_key") {
		return slog.String(a.Key, "[REDACTED]")
	}
	return a
}
