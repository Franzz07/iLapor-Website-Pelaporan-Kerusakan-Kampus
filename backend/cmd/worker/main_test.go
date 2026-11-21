package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
