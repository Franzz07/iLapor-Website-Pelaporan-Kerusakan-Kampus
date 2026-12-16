package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/config"
	"ilapor/backend/internal/dispatch"
	"ilapor/backend/internal/notification"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/httpx"
	"ilapor/backend/internal/platform/logging"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/sla"
	"ilapor/backend/internal/storage"
	"ilapor/backend/internal/technician"
)

// ReadinessPinger abstracts database ping for handler testing.
type ReadinessPinger interface {
	Ping(ctx context.Context) error
}

func main() {
	healthFlag := flag.Bool("healthcheck", false, "run HTTP health probe against local API server and exit")
	flag.Parse()

	if *healthFlag {
		addr := os.Getenv("HTTP_ADDR")
		if strings.TrimSpace(addr) == "" {
			addr = ":8080"
		}
		if err := runHealthProbe(addr); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	logger := logging.New("ilapor-api", os.Stdout)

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

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	if err := db.Ping(pingCtx); err != nil {
		logger.Warn("initial database ping failed; readiness endpoint will report not ready until DB is reachable",
			slog.String("error", err.Error()))
	}
	cancelPing()

	handler := NewHandler(logger, cfg, db, store, clock.RealClock{})

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       cfg.HTTPReadTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("api server goroutine panic", slog.Any("panic", r))
			}
		}()
		logger.Info("starting ilapor api server", slog.Any("config", cfg.SafeSummary()))
		if serveErr := srv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("listen and serve: %w", serveErr)
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining in-flight requests")
	case serveErr := <-errCh:
		if serveErr != nil {
			logger.Error("api server stopped with error", slog.String("error", serveErr.Error()))
			os.Exit(1)
		}
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShutdown()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("ilapor api server stopped cleanly")
}

// NewHandler wires the Phase 1 HTTP routes and standard middleware.
func NewHandler(logger *slog.Logger, cfg config.Config, db ReadinessPinger, store storage.Storage, clk clock.Clock) http.Handler {
	mux := http.NewServeMux()

	livenessHandler := func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"status":    "ok",
			"service":   "ilapor-api",
			"env":       cfg.AppEnv,
			"timestamp": clk.Now().Format(time.RFC3339),
		})
	}

	readinessHandler := func(w http.ResponseWriter, r *http.Request) {
		checkCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		dbStatus := "connected"
		var checkErrs []httpx.FieldError

		if db == nil {
			dbStatus = "uninitialized"
			checkErrs = append(checkErrs, httpx.FieldError{Field: "database", Message: "database pool not initialized"})
		} else if err := db.Ping(checkCtx); err != nil {
			dbStatus = "unreachable"
			checkErrs = append(checkErrs, httpx.FieldError{Field: "database", Message: "database ping failed"})
		}

		storageStatus := "writable"
		uploadDir := ""
		if store == nil {
			storageStatus = "uninitialized"
			checkErrs = append(checkErrs, httpx.FieldError{Field: "storage", Message: "shared storage not initialized"})
		} else {
			uploadDir = store.BaseDir()
			if err := store.CheckHealth(checkCtx); err != nil {
				storageStatus = "unwritable"
				checkErrs = append(checkErrs, httpx.FieldError{Field: "storage", Message: "shared upload volume is not writable"})
			}
		}

		if len(checkErrs) > 0 {
			httpx.WriteError(w, r, http.StatusServiceUnavailable, "SERVICE_NOT_READY",
				fmt.Sprintf("Service belum siap (database=%s, storage=%s).", dbStatus, storageStatus), checkErrs)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"status":     "ready",
			"service":    "ilapor-api",
			"env":        cfg.AppEnv,
			"database":   dbStatus,
			"storage":    storageStatus,
			"upload_dir": uploadDir,
			"timestamp":  clk.Now().Format(time.RFC3339),
		})
	}

	// Register direct and proxied (/api/*, /api/v1/*) health & readiness routes
	for _, path := range []string{"/healthz", "/api/healthz", "/api/v1/healthz"} {
		mux.HandleFunc("GET "+path, livenessHandler)
	}
	for _, path := range []string{"/readyz", "/api/readyz", "/api/v1/readyz"} {
		mux.HandleFunc("GET "+path, readinessHandler)
	}

	// Wire Auth, Technician, and Attachment modules when backed by a live database pool
	if dbConn, ok := db.(*database.DB); ok && dbConn != nil && dbConn.Pool() != nil {
		pool := dbConn.Pool()

		authRepo := auth.NewRepository(pool)
		authSvc := auth.NewService(authRepo, clk, cfg.SessionTTL)
		loginLimiter := auth.NewLoginRateLimiter(clk, 5, 15*time.Minute)
		loginLimiter.SetTrustedProxies(auth.MustTrustedProxyChecker(cfg.TrustedProxyCIDRs))
		authHandler := auth.NewHandler(authSvc, logger, cfg.CookieSecure, loginLimiter)
		authHandler.RegisterRoutes(mux)

		techRepo := technician.NewRepository(pool)
		techSvc := technician.NewService(techRepo).
			WithClock(clk).
			WithLinkCodeTTL(cfg.TelegramLinkCodeTTL)
		techHandler := technician.NewHandler(techSvc, authSvc, logger)
		techHandler.RegisterRoutes(mux)

		outboxRepo := notification.NewRepository(dbConn, clk)
		notifHandler := notification.NewHandler(outboxRepo, authSvc, logger)
		notifHandler.RegisterRoutes(mux)
		dispatcher := dispatch.NewService(techSvc, outboxRepo, logger)

		slaReader := sla.NewScanner(dbConn, clk, logger, sla.Config{
			ScanInterval: cfg.SLAScanInterval,
		})
		slaHandler := sla.NewHandler(slaReader, authSvc, logger)
		slaHandler.RegisterRoutes(mux)

		attRepo := attachment.NewRepository(dbConn)
		attSvc := attachment.NewService(attRepo, store, cfg.UploadMaxBytes, cfg.UploadMaxFiles).
			WithVideoMaxBytes(cfg.UploadVideoMaxBytes)
		attHandler := attachment.NewHandler(attSvc, authSvc, logger)
		attHandler.RegisterRoutes(mux)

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
		repRepo := report.NewRepository(dbConn)
		repSvc := report.NewService(repRepo, store, clk, slaPolicy, cfg.UploadMaxBytes, cfg.UploadMaxFiles).
			WithVideoMaxBytes(cfg.UploadVideoMaxBytes).
			WithDispatcher(dispatcher, logger)
		repHandler := report.NewHandler(repSvc, authSvc, logger)
		repHandler.RegisterRoutes(mux)
	}

	allowedOrigins := cfg.PublicOrigins
	if len(allowedOrigins) == 0 {
		allowedOrigins = []string{"http://localhost:3000"}
	}

	return httpx.StandardMiddleware(logger, auth.ValidateCSRFOrigin(allowedOrigins, mux))
}

func runHealthProbe(listenAddr string) error {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		port = "8080"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return fmt.Errorf("health probe request: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected health status: %d", resp.StatusCode)
	}
	return nil
}
