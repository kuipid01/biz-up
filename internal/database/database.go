package database

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/kuipid01/bizup/internal/platform/observability"
)

// Connect opens the database. An optional logger keeps GORM on the same
// structured output as the rest of the application; without one, slog.Default
// is used. SQL parameters are never logged.
func Connect(databaseURL string, loggers ...*slog.Logger) (*gorm.DB, error) {
	base := slog.Default()
	if len(loggers) > 0 && loggers[0] != nil {
		base = loggers[0]
	}
	db, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{
		Logger:         observability.NewGormLogger(base, gormlogger.Warn, 200*time.Millisecond),
		TranslateError: true,
	})
	if err != nil {
		return nil, fmt.Errorf("open database connection: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get underlying database connection: %w", err)
	}

	// Initial connection pool configuration.
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return db, nil
}
