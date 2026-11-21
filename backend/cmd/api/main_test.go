package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"ilapor/backend/internal/config"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/storage"
)

type fakePinger struct {
	err error
}

func (f fakePinger) Ping(_ context.Context) error {
	return f.err
}

func TestHealthAndReadinessEndpoints(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	store, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}
	cfg := config.Config{AppEnv: "test"}

	tests := []struct {
		name       string
		path       string
		dbErr      error
		wantStatus int
		wantField  string
		wantVal    string
	}{
		{
			name:       "direct healthz returns 200 ok",
			path:       "/healthz",
			wantStatus: http.StatusOK,
			wantField:  "status",
			wantVal:    "ok",
		},
		{
			name:       "proxied /api/v1/healthz returns 200 ok",
			path:       "/api/v1/healthz",
			wantStatus: http.StatusOK,
			wantField:  "status",
			wantVal:    "ok",
		},
		{
			name:       "readyz succeeds when db and storage healthy",
			path:       "/api/v1/readyz",
			wantStatus: http.StatusOK,
			wantField:  "status",
			wantVal:    "ready",
		},
		{
			name:       "readyz returns 503 when db unreachable",
			path:       "/api/v1/readyz",
			dbErr:      errors.New("db down"),
			wantStatus: http.StatusServiceUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHandler(logger, cfg, fakePinger{err: tt.dbErr}, store, clock.RealClock{})
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("GET %s status = %d, want %d (body=%s)", tt.path, rec.Code, tt.wantStatus, rec.Body.String())
			}
			if tt.wantField != "" {
				var payload map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
					t.Fatalf("unmarshal json: %v", err)
				}
				if got, _ := payload[tt.wantField].(string); got != tt.wantVal {
					t.Errorf("payload[%q] = %q, want %q", tt.wantField, got, tt.wantVal)
				}
			}
		})
	}
}

func TestSharedVolumeBetweenAPIAndWorker(t *testing.T) {
	ctx := context.Background()
	sharedDir := t.TempDir()

	apiStore, err := storage.NewLocalStorage(sharedDir)
	if err != nil {
		t.Fatalf("api NewLocalStorage: %v", err)
	}
	workerStore, err := storage.NewLocalStorage(sharedDir)
	if err != nil {
		t.Fatalf("worker NewLocalStorage: %v", err)
	}

	// 1. API stores a BEFORE photo on shared volume
	beforeKey := "before/report-001.jpg"
	beforeContent := []byte("\xff\xd8\xff\xe0-fake-jpeg-before")
	if err := apiStore.Put(ctx, beforeKey, bytes.NewReader(beforeContent)); err != nil {
		t.Fatalf("apiStore.Put: %v", err)
	}

	// 2. Worker reads the BEFORE photo from the same shared volume
	rc, err := workerStore.Open(ctx, beforeKey)
	if err != nil {
		t.Fatalf("workerStore.Open: %v", err)
	}
	defer rc.Close()

	var readBuf bytes.Buffer
	if _, err := readBuf.ReadFrom(rc); err != nil {
		t.Fatalf("read before photo: %v", err)
	}
	if !bytes.Equal(readBuf.Bytes(), beforeContent) {
		t.Fatalf("worker read %q, want %q", readBuf.Bytes(), beforeContent)
	}

	// 3. Worker stores an AFTER photo on the shared volume and API reads it
	afterKey := "after/report-001-after.jpg"
	afterContent := []byte("\xff\xd8\xff\xe0-fake-jpeg-after")
	if err := workerStore.Put(ctx, afterKey, bytes.NewReader(afterContent)); err != nil {
		t.Fatalf("workerStore.Put: %v", err)
	}

	apiRC, err := apiStore.Open(ctx, afterKey)
	if err != nil {
		t.Fatalf("apiStore.Open after photo: %v", err)
	}
	defer apiRC.Close()

	var afterBuf bytes.Buffer
	if _, err := afterBuf.ReadFrom(apiRC); err != nil {
		t.Fatalf("read after photo: %v", err)
	}
	if !bytes.Equal(afterBuf.Bytes(), afterContent) {
		t.Fatalf("api read %q, want %q", afterBuf.Bytes(), afterContent)
	}
}
