package routes

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/config"
	authhandler "github.com/kuipid01/bizup/internal/modules/auth/handler"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	"github.com/kuipid01/bizup/internal/modules/automations"
	businesshandler "github.com/kuipid01/bizup/internal/modules/businesses/handler"
	businessrepository "github.com/kuipid01/bizup/internal/modules/businesses/repository"
	businessservice "github.com/kuipid01/bizup/internal/modules/businesses/service"
	cataloguehandler "github.com/kuipid01/bizup/internal/modules/catalogue/handler"
	cataloguerepository "github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	catalogueservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
	"github.com/kuipid01/bizup/internal/modules/conversations"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/modules/orders"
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
	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/modules/workflows"
	"github.com/kuipid01/bizup/internal/platform/ai"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	"github.com/kuipid01/bizup/internal/platform/cloudinary"
	"github.com/kuipid01/bizup/internal/platform/email"
	"github.com/kuipid01/bizup/internal/platform/media"
	"github.com/kuipid01/bizup/internal/platform/spaces"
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
	mailSender, err := newMailSender(cfg, logger)
	if err != nil {
		return err
	}
	users := userrepository.New(db)
	authRepository := authrepository.New(db)
	authService := authservice.New(
		users, authRepository, authRepository, tokens, mailSender, cfg.JWTSecret,
	)
	auth := authhandler.New(authService)

	api := app.Group("/api/v1")
	var google *authhandler.GoogleHandler
	if cfg.GoogleClientID != "" {
		google = authhandler.NewGoogleHandler(authService, cfg, cfg.CORSAllowedOrigins)
	}
	authhandler.RegisterRoutes(
		api.Group("/auth"),
		auth,
		google,
		middleware.Authenticate(authService),
	)

	businesses := businessservice.New(businessrepository.New(db))
	businessHandler := businesshandler.New(businesses)
	protectedBusinesses := api.Group("/businesses", middleware.Authenticate(authService))
	businesshandler.RegisterRoutes(
		protectedBusinesses,
		businessHandler,
		middleware.RequireBusinessMembership(businesses),
		middleware.RequireBusinessAdmin(businesses),
	)

	mediaStore, mediaProvider, err := newMediaStore(cfg)
	if err != nil {
		return err
	}
	if mediaStore == nil {
		logger.Warn("media uploads disabled", "provider", mediaProvider, "reason", "provider credentials are not configured")
	} else {
		logger.Info("media uploads configured", "provider", mediaProvider)
	}
	var draftProvider ai.Provider = ai.Unavailable{}
	if cfg.GeminiAPIKey != "" {
		gemini, err := ai.NewGemini(ai.GeminiConfig{
			APIKey:  cfg.GeminiAPIKey,
			Model:   cfg.GeminiModel,
			BaseURL: cfg.GeminiBaseURL,
		})
		if err != nil {
			return fmt.Errorf("configure Gemini: %w", err)
		}
		draftProvider = gemini
		logger.Info("AI product draft provider configured", "provider", "gemini", "model", cfg.GeminiModel)
	} else {
		logger.Info("AI product draft provider disabled", "reason", "GEMINI_API_KEY is not set")
	}
	catalogue := cataloguehandler.New(
		catalogueservice.New(cataloguerepository.New(db)),
		mediaStore,
		catalogueservice.NewDrafter(draftProvider),
	)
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
		importservice.NewColumnMapper(draftProvider),
	))
	protectedCatalogue := api.Group(
		"/businesses/:businessID",
		middleware.Authenticate(authService),
		middleware.RequireBusinessMembership(businesses),
	)
	cataloguehandler.RegisterRoutes(protectedCatalogue, catalogue)
	importhandler.RegisterRoutes(protectedCatalogue, imports)

	pricing := pricinghandler.New(pricingservice.New(pricingrepository.New(db)))
	pricinghandler.RegisterRoutes(protectedCatalogue, pricing)

	customerRepo := customers.NewCustomerRepository(db)
	customerService := customers.NewCustomerService(customerRepo)
	customerHandler := customers.NewCustomerHandler(customerService)
	customers.RegisterRoutes(protectedCatalogue, customerHandler)

	orderRepo := orders.NewRepository(db)
	orderService := orders.NewService(orderRepo)
	orderHandler := orders.NewHandler(orderService)
	orders.RegisterRoutes(protectedCatalogue, orderHandler)

	whatsappRepo := whatsapp.NewRepository(db)
	whatsappService := whatsapp.NewService(whatsappRepo)
	whatsappHandler := whatsapp.NewHandler(whatsappService)
	whatsapp.RegisterProtectedRoutes(protectedCatalogue.Group("/integrations/whatsapp"), whatsappHandler)
	whatsapp.RegisterPublicRoutes(api.Group("/integrations/whatsapp"), whatsappHandler)

	conversationRepo := conversations.NewRepository(db)
	conversationService := conversations.NewService(conversationRepo, customerRepo, whatsappService)
	conversationHandler := conversations.NewHandler(conversationService)
	conversations.RegisterRoutes(protectedCatalogue, conversationHandler)

	wallets.PaystackBaseURL = cfg.PaystackBaseURL
	walletRepo := wallets.NewRepository(db)
	walletService := wallets.NewService(
		walletRepo,
		wallets.NewPaystackGateway(cfg.PaystackSecretKey),
		mailSender,
		wallets.Config{
			Currency:        "NGN",
			MinFundingMinor: cfg.WalletMinFundingMinor,
			AlertEmail:      cfg.WalletAlertEmail,
			CallbackURL:     cfg.WalletCallbackURL,
		},
		logger,
	)
	walletHandler := wallets.NewHandler(walletService)
	wallets.RegisterProtectedRoutes(protectedCatalogue, walletHandler)
	wallets.RegisterPublicRoutes(api, walletHandler)
	logger.Info("wallet routes registered", "payments_configured", cfg.PaystackSecretKey != "")

	workflowRepo := workflows.NewRepository(db)
	workflowNotifier := workflows.ChannelNotifier{
		"whatsapp": workflows.WhatsAppNotifier{Service: whatsappService},
		"email":    workflows.EmailNotifier{Sender: mailSender},
	}
	workflowService := workflows.NewService(
		workflowRepo,
		workflows.NewDBDeps(db, workflowNotifier, walletService),
		logger,
	)
	workflowHandler := workflows.NewHandler(workflowService)
	workflows.RegisterRoutes(protectedCatalogue, workflowHandler)
	orderService.SetEventSink(workflowService)
	dispatcherCtx, stopDispatcher := context.WithCancel(context.Background())
	workflowService.StartDispatcher(dispatcherCtx, 2*time.Second)
	app.Hooks().OnPreShutdown(func() error {
		stopDispatcher()
		return nil
	})
	logger.Info("workflow engine routes registered")

	automationsRepo := automations.NewRepository(db)
	automationsService := automations.NewService(automationsRepo)
	automationsHandler := automations.NewHandler(automationsService)
	automations.RegisterRoutes(protectedCatalogue, automationsHandler)
	automations.RegisterPublicRoutes(api, automationsHandler)

	// Automatically ingest incoming WhatsApp messages into conversations and create/match customers
	whatsappService.SetInboundHook(func(ctx context.Context, msg *whatsapp.NormalizedInboundMessage) error {
		_, err := conversationService.HandleInboundWhatsApp(
			ctx,
			msg.BusinessID,
			&msg.ConnectionID,
			msg.From,
			msg.Text,
			msg.MediaURL,
			msg.MediaType,
			msg.ProviderMessageID,
		)
		return err
	})

	userHandler := userhandler.New(userservice.New(users))
	protectedUsers := api.Group("/users", middleware.Authenticate(authService))
	userhandler.RegisterRoutes(protectedUsers, userHandler)
	logger.Info("authentication and business routes registered")
	return nil
}

func newMailSender(cfg *config.Config, logger *slog.Logger) (email.Sender, error) {
	provider := cfg.MailProvider
	if strings.EqualFold(cfg.Environment, "development") {
		provider = "demo"
	}
	if provider == "" && !strings.EqualFold(cfg.Environment, "production") {
		provider = "demo"
	}
	switch provider {
	case "demo":
		if strings.EqualFold(cfg.Environment, "production") {
			return nil, fmt.Errorf("demo mail provider cannot be used in production")
		}
		return email.NewDemoSender(logger), nil
	case "brevo":
		if err := cfg.ValidateMail(); err != nil {
			return nil, err
		}
		return email.NewBrevoSender(cfg.BrevoAPIKey, cfg.MailFrom, cfg.MailFromName), nil
	default:
		return nil, fmt.Errorf("MAIL_PROVIDER must be demo or brevo")
	}
}

// newMediaStore selects the configured provider. Cloudinary is the default;
// Spaces remains available only when explicitly selected.
func newMediaStore(cfg *config.Config) (media.Store, string, error) {
	provider := cfg.MediaProvider
	if provider == "" {
		provider = "cloudinary"
	}
	switch provider {
	case "none":
		return nil, "none", nil
	case "spaces":
		spacesStore, err := spaces.New(spaces.Config{
			Key:         cfg.SpacesKey,
			Secret:      cfg.SpacesSecret,
			Region:      cfg.SpacesRegion,
			Bucket:      cfg.SpacesBucket,
			Endpoint:    cfg.SpacesEndpoint,
			CDNEndpoint: cfg.SpacesCDNEndpoint,
			Prefix:      cfg.SpacesPrefix,
		})
		if err != nil {
			return nil, "", fmt.Errorf("configure Spaces: %w", err)
		}
		return spacesStore, "spaces", nil
	case "cloudinary":
		cloudinaryStore, err := cloudinary.New(cloudinary.Config{
			CloudName: cfg.CloudinaryCloudName,
			APIKey:    cfg.CloudinaryAPIKey,
			APISecret: cfg.CloudinaryAPISecret,
			Folder:    cfg.CloudinaryFolder,
		})
		if err != nil {
			return nil, "", fmt.Errorf("configure Cloudinary: %w", err)
		}
		return cloudinaryStore, "cloudinary", nil
	default:
		return nil, "", fmt.Errorf("unsupported MEDIA_PROVIDER %q", provider)
	}
}
