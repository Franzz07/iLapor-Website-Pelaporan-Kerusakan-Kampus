package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"ilapor/backend/internal/config"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/internal/platform/logging"
	"ilapor/backend/internal/storage"
)

// ReadinessPinger abstracts database ping for worker status inspection.
type ReadinessPinger interface {
	Ping(ctx context.Context) error
}

// WorkerMonitor tracks the liveness and readiness of the background worker process.
type WorkerMonitor struct {
	cfg               config.Config
	db                ReadinessPinger
	store             storage.Storage
	clk               clock.Clock
	lastHeartbeatNano atomic.Int64
}

// NewWorkerMonitor initializes a monitor with an initial heartbeat timestamp.
func NewWorkerMonitor(cfg config.Config, db ReadinessPinger, store storage.Storage, clk clock.Clock) *WorkerMonitor {
	m := &WorkerMonitor{
		cfg:   cfg,
		db:    db,
		store: store,
		clk:   clk,
	}
	m.RecordHeartbeat()
	return m
}

// RecordHeartbeat updates the worker's last active loop timestamp.
func (m *WorkerMonitor) RecordHeartbeat() {
	m.lastHeartbeatNano.Store(m.clk.Now().UnixNano())
}

// Handler returns an internal HTTP handler for inspecting worker process health and readiness.
func (m *WorkerMonitor) Handler(logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		lastHB := time.Unix(0, m.lastHeartbeatNano.Load()).UTC()
		maxAge := 3 * m.cfg.WorkerHeartbeatInterval
		if maxAge < 30*time.Second {
			maxAge = 30 * time.Second
		}
		if m.clk.Now().Sub(lastHB) > maxAge {
			httpx.WriteError(w, r, http.StatusServiceUnavailable, "WORKER_STALLED", "Worker heartbeat melewati batas waktu.", nil)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"status":         "ok",
			"service":        "ilapor-worker",
			"env":            m.cfg.AppEnv,
			"roles":          m.cfg.WorkerRoles,
			"last_heartbeat": lastHB.Format(time.RFC3339),
		})
	})

	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		checkCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		var errs []httpx.FieldError
		dbStatus := "connected"
		if m.db == nil {
			dbStatus = "uninitialized"
			errs = append(errs, httpx.FieldError{Field: "database", Message: "database pool not initialized"})
		} else if err := m.db.Ping(checkCtx); err != nil {
			dbStatus = "unreachable"
			errs = append(errs, httpx.FieldError{Field: "database", Message: "database ping failed"})
		}

		storageStatus := "writable"
		uploadDir := ""
		if m.store == nil {
			storageStatus = "uninitialized"
			errs = append(errs, httpx.FieldError{Field: "storage", Message: "shared storage not initialized"})
		} else {
			uploadDir = m.store.BaseDir()
			if err := m.store.CheckHealth(checkCtx); err != nil {
				storageStatus = "unwritable"
				errs = append(errs, httpx.FieldError{Field: "storage", Message: "shared upload volume not writable"})
			}
		}

		if len(errs) > 0 {
			httpx.WriteError(w, r, http.StatusServiceUnavailable, "WORKER_NOT_READY",
				"Worker belum siap memproses job.", errs)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"status":     "ready",
			"service":    "ilapor-worker",
			"roles":      m.cfg.WorkerRoles,
			"database":   dbStatus,
			"storage":    storageStatus,
			"upload_dir": uploadDir,
			"timestamp":  m.clk.Now().Format(time.RFC3339),
		})
	})

	return httpx.StandardMiddleware(logger, mux)
}

func main() {
	healthFlag := flag.Bool("healthcheck", false, "run HTTP health probe against local worker monitor and exit")
	flag.Parse()

	if *healthFlag {
		addr := os.Getenv("WORKER_HEALTH_ADDR")
		if strings.TrimSpace(addr) == "" {
			addr = "127.0.0.1:8081"
		}
		if err := runWorkerProbe(addr); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	logger := logging.New("ilapor-worker", os.Stdout)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	store, err := storage.NewLocalStorage(cfg.UploadDir)
	if err != nil {
		logger.Error("failed to initialize shared upload storage", slog.String("error", err.Error()))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to initialize database pool", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer db.Close()

	monitor := NewWorkerMonitor(cfg, db, store, clock.RealClock{})
	healthSrv := &http.Server{
		Addr:              cfg.WorkerHealthAddr,
		Handler:           monitor.Handler(logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	var wg sync.WaitGroup

	// Goroutine 1: Internal health & readiness inspection server
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				logger.Error("worker health server panic", slog.Any("panic", r))
			}
		}()
		if serveErr := healthSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("worker health server error", slog.String("error", serveErr.Error()))
		}
	}()

	// Goroutine 2: Foundation heartbeat loop (business job runners added in Phase 2/4/5/6)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				logger.Error("worker loop panic", slog.Any("panic", r))
			}
		}()
		logger.Info("starting ilapor background worker foundation", slog.Any("config", cfg.SafeSummary()))

		ticker := time.NewTicker(cfg.WorkerHeartbeatInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				logger.Info("worker loop stopping on context cancellation")
				return
			case <-ticker.C:
				monitor.RecordHeartbeat()
			}
		}
	}()

	<-ctx.Done()
	logger.Info("shutdown signal received, stopping worker")

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	_ = healthSrv.Shutdown(shutdownCtx)

	wg.Wait()
	logger.Info("ilapor background worker stopped cleanly")
}

func runWorkerProbe(addr string) error {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/readyz")
	if err != nil {
		return fmt.Errorf("worker health probe: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("worker not ready: status %d", resp.StatusCode)
	}
	return nil
}
