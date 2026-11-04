package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/pressly/goose/v3"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database"
	"github.com/kuipid01/bizup/migrations"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	command := "up"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	if len(os.Args) > 2 {
		return fmt.Errorf("usage: migrate [up|down|status|version|redo|reset]")
	}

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
		return fmt.Errorf("get database connection: %w", err)
	}
	defer sqlDB.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("configure Goose: %w", err)
	}
	goose.SetBaseFS(migrations.FS)
	if err := goose.RunContext(context.Background(), command, sqlDB, "sql"); err != nil {
		return fmt.Errorf("run Goose %s: %w", command, err)
	}
	return nil
}
