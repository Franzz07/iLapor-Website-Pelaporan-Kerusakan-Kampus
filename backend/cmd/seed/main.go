package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/config"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/logging"
)

func main() {
	logger := logging.New("ilapor-seed", os.Stdout)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	adminEmail := os.Getenv("SEED_ADMIN_EMAIL")
	adminPassword := os.Getenv("SEED_ADMIN_PASSWORD")
	adminName := os.Getenv("SEED_ADMIN_NAME")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect to database", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer db.Close()

	repo := auth.NewRepository(db.Pool())
	svc := auth.NewService(repo, clock.RealClock{}, cfg.SessionTTL)

	created, user, err := svc.SeedBootstrapAdmin(ctx, adminEmail, adminPassword, adminName)
	if err != nil {
		logger.Error("bootstrap admin seeding failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	logger.Info("bootstrap admin seed completed",
		slog.Bool("created", created),
		slog.String("user_id", user.ID),
		slog.String("email", user.Email),
		slog.String("role", user.Role),
	)
}
