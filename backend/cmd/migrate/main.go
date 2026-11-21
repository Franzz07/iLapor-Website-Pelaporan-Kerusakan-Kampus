package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"ilapor/backend/internal/config"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/logging"
	"ilapor/backend/migrations"
)

func main() {
	logger := logging.New("ilapor-migrate", os.Stdout)

	if len(os.Args) < 2 {
		logger.Error("missing subcommand; usage: migrate <up|status|down -confirm-version=N>")
		os.Exit(1)
	}
	subcmd := os.Args[1]

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	db, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect to database", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer db.Close()

	migrator, err := database.NewMigratorFromFS(db.Pool(), migrations.Files)
	if err != nil {
		logger.Error("failed to load embedded migrations", slog.String("error", err.Error()))
		os.Exit(1)
	}

	switch subcmd {
	case "up":
		applied, err := migrator.Up(ctx)
		if err != nil {
			logger.Error("migration up failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		logger.Info("migration up completed", slog.Int("applied_count", applied))

	case "status":
		statuses, err := migrator.Status(ctx)
		if err != nil {
			logger.Error("migration status check failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		for _, st := range statuses {
			state := "PENDING"
			appliedAt := ""
			if st.Applied && st.AppliedAt != nil {
				state = "APPLIED"
				appliedAt = st.AppliedAt.Format(time.RFC3339)
			}
			logger.Info("migration status",
				slog.Int64("version", st.Version),
				slog.String("name", st.Name),
				slog.String("state", state),
				slog.String("applied_at", appliedAt),
			)
		}

	case "down":
		downFlags := flag.NewFlagSet("down", flag.ExitOnError)
		confirmVer := downFlags.Int64("confirm-version", 0, "explicit active migration version to roll back (required for safety)")
		_ = downFlags.Parse(os.Args[2:])
		if *confirmVer <= 0 {
			logger.Error("migration down requires explicit -confirm-version=<active_version> to prevent accidental data loss")
			os.Exit(1)
		}
		rolledBack, err := migrator.DownLast(ctx, *confirmVer)
		if err != nil {
			logger.Error("migration down failed", slog.String("error", err.Error()))
			os.Exit(1)
		}
		logger.Info("migration down completed", slog.Int64("rolled_back_version", rolledBack))

	default:
		logger.Error(fmt.Sprintf("unknown subcommand %q; valid subcommands: up, status, down", subcmd))
		os.Exit(1)
	}
}
