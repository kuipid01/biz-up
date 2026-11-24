package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/internal/platform/logger"
	"github.com/kuipid01/bizup/internal/server"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}
	if err := cfg.ValidateJWTSecret(); err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}
	if err := cfg.ValidateCredentialEncryptionKey(); err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}

	appLogger, err := logger.New(cfg.Environment, cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("logger configuration error: %w", err)
	}

	db, err := database.Connect(cfg.DatabaseConfig.URL(), appLogger.With("module", "database"))
	if err != nil {
		return fmt.Errorf("database connection failed: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("database handle error: %w", err)
	}
	defer sqlDB.Close()

	app, err := server.New(cfg, db, appLogger)
	if err != nil {
		return fmt.Errorf("initialize server: %w", err)
	}

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	serverErrors := make(chan error, 1)

	go func() {
		appLogger.Info("starting HTTP server",
			"module", "server",
			"port", cfg.Port,
			"environment", cfg.Environment,
			"log_level", cfg.LogLevel,
			"log_payloads", cfg.LogPayloads,
		)
		serverErrors <- app.Listen(":" + strconv.Itoa(cfg.Port))
	}()

	var serverErr error
	select {
	case err := <-serverErrors:
		if err != nil {
			appLogger.Error("HTTP server stopped", "error", err)
			serverErr = fmt.Errorf("HTTP server stopped: %w", err)
		}
	case <-ctx.Done():
		appLogger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer cancel()

	if err := app.ShutdownWithContext(shutdownCtx); err != nil {
		serverErr = errors.Join(serverErr, fmt.Errorf("graceful shutdown failed: %w", err))
	}

	appLogger.Info("application stopped")
	return serverErr
}
