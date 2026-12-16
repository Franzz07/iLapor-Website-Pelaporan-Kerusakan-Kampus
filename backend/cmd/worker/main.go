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

	"ilapor/backend/internal/analysis"
	"ilapor/backend/internal/analysis/gemini"
	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/config"
	"ilapor/backend/internal/dispatch"
	"ilapor/backend/internal/jobs"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/internal/platform/logging"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/sla"
	"ilapor/backend/internal/storage"
	"ilapor/backend/internal/technician"
	"ilapor/backend/internal/telegram"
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

	// Goroutine 2: Foundation heartbeat loop
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				logger.Error("worker loop panic", slog.Any("panic", r))
			}
		}()
		logger.Info("starting ilapor background worker", slog.Any("config", cfg.SafeSummary()))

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

	// Wire Job Queue, Report Service, MockAnalyzer, and AI Runner / Reaper roles
	clk := clock.RealClock{}
	slaPolicy := report.SLAPolicy{
		ManualReview: cfg.SLAManualReview,
		P5Response:   cfg.SLAP5Response,
		P5Resolution: cfg.SLAP5Resolution,
		P4Response:   cfg.SLAP4Response,
		P4Resolution: cfg.SLAP4Resolution,
		P3Response:   cfg.SLAP3Response,
		P3Resolution: cfg.SLAP3Resolution,
		P2Response:   cfg.SLAP2Response,
		P2Resolution: cfg.SLAP2Resolution,
		P1Response:   cfg.SLAP1Response,
		P1Resolution: cfg.SLAP1Resolution,
	}
	techRepo := technician.NewRepository(db.Pool())
	techSvc := technician.NewService(techRepo).
		WithClock(clk).
		WithLinkCodeTTL(cfg.TelegramLinkCodeTTL)
	attRepo := attachment.NewRepository(db)
	attSvc := attachment.NewService(attRepo, store, cfg.UploadMaxBytes, cfg.UploadMaxFiles).
		WithVideoMaxBytes(cfg.UploadVideoMaxBytes)
	outboxRepo := notification.NewRepository(db, clk)
	dispatcher := dispatch.NewService(techSvc, outboxRepo, logger)

	repRepo := report.NewRepository(db)
	repSvc := report.NewService(repRepo, store, clk, slaPolicy, cfg.UploadMaxBytes, cfg.UploadMaxFiles).
		WithVideoMaxBytes(cfg.UploadVideoMaxBytes).
		WithDispatcher(dispatcher, logger)

	jobRepo := jobs.NewRepository(db, clk)
	analysisRepo := analysis.NewRepository(db)
	analyzer, aiModel, promptVer := buildAIAnalyzer(cfg, logger)

	aiRunner := analysis.NewRunner(jobRepo, analysisRepo, repSvc, analyzer, store, clk, logger, analysis.RunnerConfig{
		WorkerID:       jobs.NewWorkerID(),
		Provider:       cfg.AIProvider,
		Model:          aiModel,
		PromptVersion:  promptVer,
		Concurrency:    cfg.WorkerAIConcurrency,
		PollInterval:   cfg.AIPollInterval,
		ReaperInterval: cfg.JobReaperInterval,
		JobLease:       cfg.AIJobLease,
		AnalyzeTimeout: cfg.AITimeout,
		RetryBase:      cfg.AIRetryBase,
		RetryMax:       cfg.AIRetryMax,
		MaxPhotoBytes:  cfg.UploadMaxBytes,
		MaxPhotos:      cfg.UploadMaxFiles,
	})

	hasRole := func(target string) bool {
		for _, r := range cfg.WorkerRoles {
			if strings.EqualFold(strings.TrimSpace(r), target) {
				return true
			}
		}
		return false
	}

	if hasRole("ai") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("starting worker AI job runner role",
				slog.String("worker_id", aiRunner.WorkerID()),
				slog.Int("concurrency", cfg.WorkerAIConcurrency),
				slog.String("provider", cfg.AIProvider),
			)
			aiRunner.RunAIRunnerLoop(ctx)
		}()
	}

	if hasRole("reaper") {
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("starting worker stuck-job reaper role",
				slog.String("worker_id", aiRunner.WorkerID()),
				slog.String("interval", cfg.JobReaperInterval.String()),
			)
			aiRunner.RunReaperLoop(ctx)
		}()
	}

	if hasRole("sla") {
		slaScanner := sla.NewScanner(db, clk, logger, sla.Config{
			ScanInterval: cfg.SLAScanInterval,
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("starting worker SLA 24/7 scanner role",
				slog.String("scan_interval", cfg.SLAScanInterval.String()),
			)
			slaScanner.RunLoop(ctx)
		}()
	}

	if cfg.TelegramEnabled && strings.TrimSpace(cfg.TelegramBotToken) == "" {
		logger.Warn("TELEGRAM_ENABLED is true but TELEGRAM_BOT_TOKEN is empty; skipping telegram outbox and poller roles")
	} else if cfg.TelegramEnabled {
		// Separate HTTP/1.1 clients isolate long-polling getUpdates from large multipart photo uploads.
		pollerClient := telegram.NewClient(cfg.TelegramBotToken, telegram.WithHTTPClient(
			telegram.DefaultHTTPClient(cfg.TelegramPollTimeout+20*time.Second),
		))
		outboxClient := telegram.NewClient(cfg.TelegramBotToken, telegram.WithHTTPClient(
			telegram.DefaultHTTPClient(60*time.Second),
		))

		if hasRole("outbox") {
			outboxSender := telegram.NewOutboxSender(outboxClient, store, cfg.UploadMaxBytes, logger)
			outboxRunner := notification.NewRunner(outboxRepo, outboxSender, logger, notification.RunnerConfig{
				WorkerID: jobs.NewWorkerID(),
			})
			wg.Add(1)
			go func() {
				defer wg.Done()
				logger.Info("starting worker telegram outbox delivery role")
				outboxRunner.RunLoop(ctx)
			}()
		}

		if hasRole("telegram") {
			tgHandler := telegram.NewHandler(outboxClient, techSvc, repSvc, attSvc, outboxRepo, store, cfg.UploadMaxBytes, logger).
				WithGroupInviteURLs(cfg.TelegramClassroomGroupInviteURL, cfg.TelegramInfraGroupInviteURL)
			tgPoller := telegram.NewPoller(db, pollerClient, tgHandler, logger, telegram.PollerConfig{
				PollTimeout: cfg.TelegramPollTimeout,
			})
			wg.Add(1)
			go func() {
				defer wg.Done()
				logger.Info("starting worker singleton telegram long poller role",
					slog.String("poll_timeout", cfg.TelegramPollTimeout.String()),
				)
				tgPoller.Run(ctx)
			}()
		}
	}

	<-ctx.Done()
	logger.Info("shutdown signal received, stopping worker")

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	_ = healthSrv.Shutdown(shutdownCtx)

	wg.Wait()
	logger.Info("ilapor background worker stopped cleanly")
}

func buildAIAnalyzer(cfg config.Config, logger *slog.Logger) (analysis.Analyzer, string, string) {
	if strings.EqualFold(strings.TrimSpace(cfg.AIProvider), analysis.ProviderGemini) {
		ga := gemini.NewAnalyzer(gemini.Config{
			APIKey: cfg.GeminiAPIKey,
			Model:  cfg.GeminiModel,
		})
		if strings.TrimSpace(cfg.GeminiAPIKey) == "" && logger != nil {
			logger.Warn("AI_PROVIDER is set to gemini without GEMINI_API_KEY; AI jobs will transition directly to NEEDS_REVIEW",
				slog.String("model", ga.Model()),
			)
		}
		return ga, ga.Model(), ga.PromptVersion()
	}

	ma := analysis.NewMockAnalyzer()
	return ma, "mock-deterministic-v1", ma.PromptVersion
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
