package main

import (
	"os"

	"ilapor/backend/internal/platform/logging"
)

func main() {
	logger := logging.New("ilapor-seed", os.Stdout)
	logger.Info("seed command foundation ready; idempotent admin & group seeding will be implemented in Phase 2")
}
