package main

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"ilapor/backend/internal/auth"
	"ilapor/backend/internal/config"
	"ilapor/backend/internal/platform/clock"
	"ilapor/backend/internal/platform/database"
	"ilapor/backend/internal/platform/logging"
	"ilapor/backend/internal/technician"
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

	seedTelegramGroups(ctx, technician.NewService(technician.NewRepository(db.Pool())), logger)
}

func seedTelegramGroups(ctx context.Context, techSvc *technician.Service, logger *slog.Logger) {
	classSpec := technician.SpecializationClassroom
	infraSpec := technician.SpecializationPublicInfrastructure
	specs := []struct {
		envKey  string
		title   string
		purpose string
		spec    *string
	}{
		{"SEED_TG_CLASSROOM_CHAT_ID", "Grup Teknisi Ruang Kelas", technician.GroupPurposeTechnician, &classSpec},
		{"SEED_TG_INFRA_CHAT_ID", "Grup Teknisi Infrastruktur Umum", technician.GroupPurposeTechnician, &infraSpec},
		{"SEED_TG_ADMIN_CHAT_ID", "Grup Alert Admin", technician.GroupPurposeAdminAlert, nil},
		{"SEED_TG_ESCALATION_CHAT_ID", "Grup Eskalasi SLA", technician.GroupPurposeEscalation, nil},
	}

	active := true
	for _, item := range specs {
		raw := strings.TrimSpace(os.Getenv(item.envKey))
		if raw == "" {
			continue
		}
		chatID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || chatID == 0 {
			logger.Warn("skipping invalid telegram seed chat id", slog.String("env", item.envKey))
			continue
		}
		grp, err := techSvc.UpsertTelegramGroupByAdmin(ctx, technician.AdminUpsertGroupInput{
			ChatID:         chatID,
			Title:          item.title,
			Purpose:        item.purpose,
			Specialization: item.spec,
			IsActive:       &active,
		})
		if err != nil {
			logger.Warn("failed to seed telegram group",
				slog.String("env", item.envKey),
				slog.String("error", err.Error()),
			)
			continue
		}
		logger.Info("telegram group seeded",
			slog.String("env", item.envKey),
			slog.String("group_id", grp.ID),
			slog.String("purpose", grp.Purpose),
			slog.Int64("chat_id", grp.ChatID),
		)
	}
}
