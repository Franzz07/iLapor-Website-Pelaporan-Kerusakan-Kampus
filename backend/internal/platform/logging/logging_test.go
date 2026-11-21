package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestLoggerRedactsSensitiveKeys(t *testing.T) {
	var buf bytes.Buffer
	logger := New("test-service", &buf)

	logger.Info("testing redaction",
		slog.String("app_env", "development"),
		slog.String("password", "super-secret-pass"),
		slog.String("gemini_api_key", "AIza-secret"),
		slog.String("telegram_bot_token", "12345:ABC-secret"),
		slog.String("database_url", "postgres://user:secret@localhost:5432/db"),
	)

	out := buf.String()
	for _, leaked := range []string{"super-secret-pass", "AIza-secret", "12345:ABC-secret", "user:secret"} {
		if strings.Contains(out, leaked) {
			t.Errorf("log output leaked sensitive value %q: %s", leaked, out)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("expected [REDACTED] in log output: %s", out)
	}
}
