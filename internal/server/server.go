package server

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/server/middleware"
	"github.com/kuipid01/bizup/internal/server/routes"
)

func New(
	cfg *config.Config,
	db *gorm.DB,
	logger *slog.Logger,
) (*fiber.App, error) {
	app := fiber.New(fiber.Config{
		AppName:      cfg.AppName,
		BodyLimit:    110 << 20,
		ReadTimeout:  5 * time.Minute,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  60 * time.Second,
		ErrorHandler: middleware.ErrorHandler(logger),
	})

	app.Use(middleware.Recovery(logger))
	app.Use(requestid.New())
	app.Use(middleware.RequestLogger(logger))
	app.Use(middleware.CORS(cfg.CORSAllowedOrigins))

	if err := routes.Register(app, db, cfg, logger); err != nil {
		return nil, fmt.Errorf("register routes: %w", err)
	}

	logger.Info("HTTP server initialized",
		"app", cfg.AppName,
		"environment", cfg.Environment,
	)

	return app, nil
}
