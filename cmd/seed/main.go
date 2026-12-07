package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	email := flag.String("email", "kuipid01@gmail.com", "Owner email address of the store to seed")
	businessID := flag.String("business-id", "", "Optional explicit business UUID override")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := run(ctx, logger, *email, *businessID); err != nil {
		logger.Error("store seeding failed", "error", err)
		os.Exit(1)
	}
}

// run loads runtime config, connects to PostgreSQL, and executes the store seed workflow.
func run(ctx context.Context, logger *slog.Logger, email, businessIDOverride string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	db, err := database.Connect(cfg.DatabaseConfig.URL())
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("get sql db: %w", err)
	}
	defer sqlDB.Close()

	seeder := NewStoreSeeder(db, logger)
	summary, err := seeder.SeedByOwnerEmail(ctx, email, businessIDOverride)
	if err != nil {
		return err
	}

	logger.Info("store seeding completed successfully",
		"business_id", summary.BusinessID,
		"business_name", summary.BusinessName,
		"currency", summary.Currency,
		"categories_created", summary.CategoriesCreated,
		"products_created", summary.ProductsCreated,
		"variants_seeded", summary.VariantsSeeded,
		"customers_created", summary.CustomersCreated,
		"orders_created", summary.OrdersCreated,
	)
	return nil
}
