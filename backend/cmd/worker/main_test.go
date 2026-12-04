package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ilapor/backend/internal/analysis"
	"ilapor/backend/internal/config"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/storage"
)

type fakeWorkerPinger struct {
	err error
}

func (f fakeWorkerPinger) Ping(_ context.Context) error {
	return f.err
}

func TestWorkerMonitorHealthAndReadiness(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}
	cfg := config.Config{
		AppEnv:                  "test",
		WorkerRoles:             []string{"ai", "outbox", "sla", "reaper", "telegram"},
		WorkerHeartbeatInterval: 10 * time.Second,
	}

	mon := NewWorkerMonitor(cfg, fakeWorkerPinger{}, store, clock.RealClock{})
	h := mon.Handler(logger)

	for _, path := range []string{"/healthz", "/readyz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}
}

func TestBuildAIAnalyzerProviderSelectionAndEmptyKeySafety(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	// 1. Default mock provider
	mockAz, mockModel, _ := buildAIAnalyzer(config.Config{AIProvider: "mock"}, logger)
	if mockModel != "mock-deterministic-v1" {
		t.Fatalf("expected mock model, got %q", mockModel)
	}
	res, err := mockAz.Analyze(context.Background(), analysis.Input{
		ReportID:    "10000000-0000-4000-8000-000000000001",
		Description: "Proyektor ruang kuliah mati total.",
	})
	if err != nil || res.Provider != analysis.ProviderMock {
		t.Fatalf("expected MockAnalyzer success, got res=%+v err=%v", res, err)
	}

	// 2. Gemini provider with empty key -> does not panic/crash, logs warning, returns ErrMissingAPIKey on Analyze
	logBuf.Reset()
	gemAz, gemModel, gemPrompt := buildAIAnalyzer(config.Config{
		AIProvider:   "gemini",
		GeminiAPIKey: "",
		GeminiModel:  "gemini-3.8-flash",
	}, logger)
	if gemModel != "gemini-3.8-flash" || gemPrompt != analysis.DefaultGeminiPromptVersion {
		t.Fatalf("unexpected gemini metadata: model=%q prompt=%q", gemModel, gemPrompt)
	}
	if !strings.Contains(logBuf.String(), "GEMINI_API_KEY") {
		t.Fatalf("expected startup warning when GEMINI_API_KEY is empty, got logs: %s", logBuf.String())
	}
	if _, err := gemAz.Analyze(context.Background(), analysis.Input{
		ReportID:    "10000000-0000-4000-8000-000000000002",
		Description: "Lampu koridor mati.",
	}); !errors.Is(err, analysis.ErrMissingAPIKey) {
		t.Fatalf("expected ErrMissingAPIKey when GEMINI_API_KEY empty, got %v", err)
	}
}
