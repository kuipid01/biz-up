package routes

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/config"
	authhandler "github.com/kuipid01/bizup/internal/modules/auth/handler"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	businesshandler "github.com/kuipid01/bizup/internal/modules/businesses/handler"
	businessrepository "github.com/kuipid01/bizup/internal/modules/businesses/repository"
	businessservice "github.com/kuipid01/bizup/internal/modules/businesses/service"
	cataloguehandler "github.com/kuipid01/bizup/internal/modules/catalogue/handler"
	cataloguerepository "github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	catalogueservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
	pricinghandler "github.com/kuipid01/bizup/internal/modules/pricing/handler"
	pricingrepository "github.com/kuipid01/bizup/internal/modules/pricing/repository"
	pricingservice "github.com/kuipid01/bizup/internal/modules/pricing/service"
	importhandler "github.com/kuipid01/bizup/internal/modules/productimports/handler"
	importrepository "github.com/kuipid01/bizup/internal/modules/productimports/repository"
	importservice "github.com/kuipid01/bizup/internal/modules/productimports/service"
	importstorage "github.com/kuipid01/bizup/internal/modules/productimports/storage"
	userhandler "github.com/kuipid01/bizup/internal/modules/users/handler"
	userrepository "github.com/kuipid01/bizup/internal/modules/users/repository"
	userservice "github.com/kuipid01/bizup/internal/modules/users/service"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	"github.com/kuipid01/bizup/internal/server/middleware"
)

// Register installs health, authentication, business, user, and catalogue routes.
func Register(app *fiber.App, db *gorm.DB, cfg *config.Config, logger *slog.Logger) error {
	app.Get("/health/live", func(c fiber.Ctx) error {
		return c.Status(http.StatusOK).JSON(fiber.Map{
			"status": "alive",
		})
	})

	app.Get("/health/ready", func(c fiber.Ctx) error {
		sqlDB, err := db.DB()
		if err != nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{
				"status": "not_ready",
				"error":  "database unavailable",
			})
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		if err := sqlDB.PingContext(ctx); err != nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{
				"status": "not_ready",
				"error":  "database connection failed",
			})
		}

		return c.JSON(fiber.Map{
			"status": "ready",
		})
	})

	tokens, err := platformauth.NewTokens([]byte(cfg.JWTSecret))
	if err != nil {
		return err
	}
	users := userrepository.New(db)
	authService := authservice.New(users, authrepository.New(db), tokens)
	auth := authhandler.New(authService)

	api := app.Group("/api/v1")
	authRoutes := api.Group("/auth")
	authRoutes.Post("/register", auth.Register)
	authRoutes.Post("/login", auth.Login)
	authRoutes.Post("/refresh", auth.Refresh)
	authRoutes.Post("/logout", auth.Logout)
	if cfg.GoogleClientID != "" {
		google := authhandler.NewGoogleHandler(authService, cfg)
		authRoutes.Get("/google", google.Start)
		authRoutes.Get("/google/callback", google.Callback)
	} else {
		authRoutes.Get("/google", authhandler.GoogleUnavailable)
		authRoutes.Get("/google/callback", authhandler.GoogleUnavailable)
	}

	businesses := businessservice.New(businessrepository.New(db))
	businessHandler := businesshandler.New(businesses)
	protectedBusinesses := api.Group("/businesses", middleware.Authenticate(authService))
	protectedBusinesses.Post("/", businessHandler.Create)
	protectedBusinesses.Get("/:businessID",
		middleware.RequireBusinessMembership(businesses),
		businessHandler.Get,
	)
	catalogue := cataloguehandler.New(catalogueservice.New(cataloguerepository.New(db)))
	importDirectory := cfg.ImportStorageDir
	if importDirectory == "" {
		importDirectory = filepath.Join(os.TempDir(), "bizup-imports")
	}
	importFiles, err := importstorage.NewLocalFileStore(importDirectory)
	if err != nil {
		return err
	}
	imports := importhandler.New(importservice.New(
		importrepository.New(db),
		cataloguerepository.New(db),
		importFiles,
	))
	protectedCatalogue := api.Group(
		"/businesses/:businessID",
		middleware.Authenticate(authService),
		middleware.RequireBusinessMembership(businesses),
	)
	protectedCatalogue.Post("/categories", catalogue.CreateCategory)
	protectedCatalogue.Get("/categories", catalogue.ListCategories)
	protectedCatalogue.Get("/categories/:categoryID", catalogue.GetCategory)
	protectedCatalogue.Patch("/categories/:categoryID", catalogue.UpdateCategory)
	protectedCatalogue.Delete("/categories/:categoryID", catalogue.DeleteCategory)
	protectedCatalogue.Post("/products", catalogue.CreateProduct)
	protectedCatalogue.Get("/products", catalogue.ListProducts)
	protectedCatalogue.Get("/products/:productID", catalogue.GetProduct)
	protectedCatalogue.Patch("/products/:productID", catalogue.UpdateProduct)
	protectedCatalogue.Delete("/products/:productID", catalogue.DeleteProduct)
	protectedCatalogue.Post("/imports", imports.StageCSV)
	protectedCatalogue.Get("/imports/:importID", imports.GetPreview)
	protectedCatalogue.Post("/imports/:importID/approve", imports.ApproveRows)
	protectedCatalogue.Post("/imports/:importID/commit", imports.CommitApprovedRows)
	pricing := pricinghandler.New(pricingservice.New(pricingrepository.New(db)))
	protectedCatalogue.Post("/pricing/offers", pricing.CreateOffer)
	userHandler := userhandler.New(userservice.New(users))
	protectedUsers := api.Group("/users", middleware.Authenticate(authService))
	protectedUsers.Get("/me", userHandler.Get)
	protectedUsers.Patch("/me", userHandler.UpdateProfile)
	logger.Info("authentication and business routes registered")
	return nil
}
