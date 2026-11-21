package httpx

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStandardMiddlewareAndErrorEnvelope(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ok", func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /panic", func(w http.ResponseWriter, r *http.Request) {
		panic("unexpected failure")
	})

	handler := StandardMiddleware(logger, mux)

	t.Run("sets security headers and request id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/ok", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("X-Frame-Options = %q, want DENY", got)
		}
		if got := rec.Header().Get("X-Request-ID"); got == "" {
			t.Error("expected non-empty X-Request-ID header")
		}
	})

	t.Run("recovers panic and returns standard 500 error envelope", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/panic", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		body, _ := io.ReadAll(rec.Body)
		var env ErrorEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if env.Error.Code != "INTERNAL_ERROR" {
			t.Errorf("error.code = %q, want INTERNAL_ERROR", env.Error.Code)
		}
		if env.Error.RequestID == "" {
			t.Error("expected request_id in error envelope")
		}
	})
}
