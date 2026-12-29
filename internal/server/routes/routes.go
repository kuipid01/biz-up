package routes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/config"
	"github.com/kuipid01/bizup/internal/database/models"
	"github.com/kuipid01/bizup/internal/modules/analytics"
	authhandler "github.com/kuipid01/bizup/internal/modules/auth/handler"
	authrepository "github.com/kuipid01/bizup/internal/modules/auth/repository"
	authservice "github.com/kuipid01/bizup/internal/modules/auth/service"
	"github.com/kuipid01/bizup/internal/modules/automations"
	"github.com/kuipid01/bizup/internal/modules/billing"
	businesshandler "github.com/kuipid01/bizup/internal/modules/businesses/handler"
	businessrepository "github.com/kuipid01/bizup/internal/modules/businesses/repository"
	businessservice "github.com/kuipid01/bizup/internal/modules/businesses/service"
	cataloguehandler "github.com/kuipid01/bizup/internal/modules/catalogue/handler"
	cataloguerepository "github.com/kuipid01/bizup/internal/modules/catalogue/repository"
	catalogueservice "github.com/kuipid01/bizup/internal/modules/catalogue/service"
	"github.com/kuipid01/bizup/internal/modules/conversations"
	"github.com/kuipid01/bizup/internal/modules/conversations/assistant"
	"github.com/kuipid01/bizup/internal/modules/customers"
	"github.com/kuipid01/bizup/internal/modules/deliveries"
	"github.com/kuipid01/bizup/internal/modules/deliveryhub"
	"github.com/kuipid01/bizup/internal/modules/emailstudio"
	"github.com/kuipid01/bizup/internal/modules/integrations/whatsapp"
	"github.com/kuipid01/bizup/internal/modules/orders"
	pricinghandler "github.com/kuipid01/bizup/internal/modules/pricing/handler"
	pricingrepository "github.com/kuipid01/bizup/internal/modules/pricing/repository"
	pricingservice "github.com/kuipid01/bizup/internal/modules/pricing/service"
	importhandler "github.com/kuipid01/bizup/internal/modules/productimports/handler"
	importrepository "github.com/kuipid01/bizup/internal/modules/productimports/repository"
	importservice "github.com/kuipid01/bizup/internal/modules/productimports/service"
	importstorage "github.com/kuipid01/bizup/internal/modules/productimports/storage"
	"github.com/kuipid01/bizup/internal/modules/staff"
	userhandler "github.com/kuipid01/bizup/internal/modules/users/handler"
	userrepository "github.com/kuipid01/bizup/internal/modules/users/repository"
	userservice "github.com/kuipid01/bizup/internal/modules/users/service"
	"github.com/kuipid01/bizup/internal/modules/wallets"
	"github.com/kuipid01/bizup/internal/modules/workflows"
	"github.com/kuipid01/bizup/internal/platform/ai"
	platformauth "github.com/kuipid01/bizup/internal/platform/auth"
	"github.com/kuipid01/bizup/internal/platform/cache"
	"github.com/kuipid01/bizup/internal/platform/cloudinary"
	"github.com/kuipid01/bizup/internal/platform/crypto"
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
	mailTransport, err := newMailSender(cfg, logger)
	if err != nil {
		return err
	}
	if demoSender, ok := mailTransport.(*email.DemoSender); ok {
		// Development only: newMailSender never returns the demo sender in
		// production, so this inbox cannot exist on a production server.
		registerDevMailOutbox(app, demoSender, logger)
	}
	mailSender := email.NewMailer(mailTransport, logger, cfg.MailSendLive)
	// The shared email brand: Biztika logo images and site address, read
	// once from configuration so every rendered email carries them.
	email.ConfigureBrand(email.Brand{
		SiteURL:     cfg.PublicWebURL,
		LogoURL:     cfg.EmailLogoURL,
		LogoDarkURL: cfg.EmailLogoDarkURL,
	})
	users := userrepository.New(db)
	authRepository := authrepository.New(db)
	authService := authservice.New(
		users, authRepository, authRepository, tokens, mailSender, cfg.JWTSecret,
		logger, cfg.Environment,
	)
	auth := authhandler.New(authService)

	api := app.Group("/api/v1")
	var google *authhandler.GoogleHandler
	if cfg.GoogleClientID != "" {
		google = authhandler.NewGoogleHandler(authService, cfg, cfg.CORSAllowedOrigins)
	}
	authhandler.RegisterRoutes(
		api.Group("/auth", middleware.RateLimit(120, time.Minute)),
		auth,
		google,
		middleware.Authenticate(authService),
		middleware.RateLimit(20, time.Minute),
	)

	businesses := businessservice.New(businessrepository.New(db))
	authorizationCache := cache.NewClientFromURL(cfg.RedisURL, logger)
	businesses.SetCache(authorizationCache)
	walletRepo := wallets.NewRepository(db)
	billingRepo := billing.NewRepository(db)
	billingService := billing.New(billingRepo, walletRepo, billing.Config{Currency: "NGN"})
	billingService.SetCache(authorizationCache)
	businesses.SetWorkspacePolicy(billingService)
	businessHandler := businesshandler.New(businesses)
	businessHandler.SetEntitlements(billingService)
	businessHandler.SetDeletionVerifier(authService)
	protectedBusinesses := api.Group(
		"/businesses",
		middleware.Authenticate(authService),
		middleware.RequireBusinessPermission(businesses, businessPermissionForRoute),
	)
	businesshandler.RegisterRoutes(
		protectedBusinesses,
		businessHandler,
		middleware.RequireBusinessMembership(businesses),
		middleware.RequireBusinessAdmin(businesses),
	)

	// Account-level workspace recovery. These routes work while a workspace is
	// pending deletion, when the normal workspace middleware denies access.
	accountGroup := api.Group("/account", middleware.Authenticate(authService))
	accountGroup.Get("/workspace-deletions", businessHandler.PendingDeletions)
	accountGroup.Post("/workspace-deletions/:businessID/cancel", businessHandler.CancelDeletion)

	mediaStore, mediaProvider, err := newMediaStore(cfg)
	if err != nil {
		return err
	}
	if mediaStore == nil {
		logger.Warn("media uploads disabled", "provider", mediaProvider, "reason", "provider credentials are not configured")
	} else {
		logger.Info("media uploads configured", "provider", mediaProvider)
	}
	if mediaStore != nil {
		if deleter, ok := mediaStore.(media.Deleter); ok {
			businesses.AddMediaDeleter(deleter)
		}
	}
	deliveryMediaStore := mediaStore
	if deliveryMediaStore == nil {
		deliveryMediaDir := filepath.Join(os.TempDir(), "biztika-delivery-media")
		deliveryMediaOrigin := strings.TrimRight(cfg.PublicAPIBaseURL, "/")
		if deliveryMediaOrigin == "" {
			deliveryMediaOrigin = fmt.Sprintf("http://localhost:%d", cfg.Port)
		}
		localMedia, err := media.NewLocal(deliveryMediaDir, deliveryMediaOrigin+"/media/delivery")
		if err != nil {
			return fmt.Errorf("configure local delivery media: %w", err)
		}
		app.Get("/media/delivery/:name", func(c fiber.Ctx) error {
			name := c.Params("name")
			if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
				return fiber.NewError(http.StatusNotFound, "image not found")
			}
			return c.SendFile(filepath.Join(deliveryMediaDir, name))
		})
		deliveryMediaStore = localMedia
		logger.Warn("delivery media is using local disk", "directory", deliveryMediaDir, "reason", "provider credentials are not configured")
	}
	if deleter, ok := deliveryMediaStore.(media.Deleter); ok {
		businesses.AddMediaDeleter(deleter)
	}
	if cfg.ExportStorageDir != "" {
		businesses.SetExportDirectory(cfg.ExportStorageDir)
	}
	var draftProvider ai.Provider = ai.Unavailable{}
	aiProviderName := ""
	aiModelName := ""
	useOpenAI := cfg.AIProvider == "openai" || (cfg.AIProvider == "" && cfg.OpenAIAPIKey != "")
	if useOpenAI && cfg.OpenAIAPIKey != "" {
		openai, err := ai.NewOpenAI(ai.OpenAIConfig{APIKey: cfg.OpenAIAPIKey, Model: cfg.OpenAIModel, BaseURL: cfg.OpenAIBaseURL})
		if err != nil {
			return fmt.Errorf("configure OpenAI: %w", err)
		}
		draftProvider = openai
		aiProviderName = "openai"
		aiModelName = cfg.OpenAIModel
		logger.Info("AI product draft provider configured", "provider", "openai", "model", cfg.OpenAIModel)
	} else if cfg.GeminiAPIKey != "" {
		gemini, err := ai.NewGemini(ai.GeminiConfig{
			APIKey:  cfg.GeminiAPIKey,
			Model:   cfg.GeminiModel,
			BaseURL: cfg.GeminiBaseURL,
		})
		if err != nil {
			return fmt.Errorf("configure Gemini: %w", err)
		}
		draftProvider = gemini
		aiProviderName = "gemini"
		aiModelName = cfg.GeminiModel
		logger.Info("AI product draft provider configured", "provider", "gemini", "model", cfg.GeminiModel)
	} else {
		logger.Info("AI product draft provider disabled", "reason", "no GEMINI_API_KEY or OPENAI_API_KEY is set")
	}
	providerGate := assistant.NewProviderGate(assistant.GateConfig{
		MaxConcurrent:        cfg.GeminiMaxConcurrent,
		RequestsPerMinute:    cfg.GeminiRequestsPerMinute,
		InputTokensPerMinute: cfg.GeminiInputTokensPerMinute,
		Provider:             aiProviderName,
		Model:                aiModelName,
		DB:                   db,
		Cooldown:             cfg.GeminiCooldown,
	})
	draftProvider = assistant.NewGatewayProvider(draftProvider, providerGate)
	catalogueDrafter := catalogueservice.NewDrafter(draftProvider)
	catalogueService := catalogueservice.New(cataloguerepository.New(db))
	catalogue := cataloguehandler.New(
		catalogueService,
		mediaStore,
		catalogueDrafter,
	)
	importDirectory := cfg.ImportStorageDir
	if importDirectory == "" {
		importDirectory = filepath.Join(os.TempDir(), "biztika-imports")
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
		middleware.RequireBusinessPermission(businesses, businessPermissionForRoute),
		middleware.RequireBusinessSubscription(billingService),
	)
	cataloguehandler.RegisterRoutes(protectedCatalogue, catalogue)
	importhandler.RegisterRoutes(protectedCatalogue, imports)

	pricingService := pricingservice.New(pricingrepository.New(db))
	pricing := pricinghandler.New(pricingService)
	pricinghandler.RegisterRoutes(protectedCatalogue, pricing)

	customerRepo := customers.NewCustomerRepository(db)
	customerService := customers.NewCustomerService(customerRepo)
	customerHandler := customers.NewCustomerHandler(customerService)
	customers.RegisterRoutes(protectedCatalogue, customerHandler)

	orderRepo := orders.NewRepository(db)
	orderService := orders.NewService(orderRepo)
	orderHandler := orders.NewHandler(orderService)
	orders.RegisterRoutes(protectedCatalogue, orderHandler)
	deliveryHubService := deliveryhub.NewService(deliveryhub.NewRepository(db))
	deliveryHubHandler := deliveryhub.NewHandler(deliveryHubService)
	deliveryhub.RegisterRoutes(protectedCatalogue, deliveryHubHandler)
	deliveryhub.RegisterPublicRoutes(api, deliveryHubHandler)
	deliveryService := deliveries.NewService(deliveries.NewRepository(db))
	deliveryHandler := deliveries.NewHandler(deliveryService)
	deliveryHandler.SetSecureCookies(cfg.Environment == "production")
	deliveryHandler.SetMediaStore(deliveryMediaStore)
	deliveries.RegisterRoutes(protectedCatalogue, deliveryHandler)
	deliveries.RegisterPublicRoutes(api, deliveryHandler)
	orderService.SetDeliveryCanceller(deliveryService)
	orderService.SetDeliveryFeeUpdater(deliveryService)
	// Collecting cash marks the order paid, so the order module keeps its own
	// paid event and status rules.
	deliveryService.SetOrderSettler(orderService)
	analyticsRepo := analytics.NewRepository(db)
	analyticsService := analytics.NewService(analyticsRepo, nil)
	analyticsService.SetEntitlements(billingService)
	analyticsService.SetAI(draftProvider, billingService)
	analyticsService.SetCache(authorizationCache)
	if cfg.AIAnalystMaxDatasets > 0 {
		if err := analyticsService.SetAIAnalystMaxDatasets(cfg.AIAnalystMaxDatasets); err != nil {
			return fmt.Errorf("configure analytics dataset limit: %w", err)
		}
	}
	if aiProviderName != "" {
		logger.Info("AI business analyst provider configured", "provider", aiProviderName, "model", aiModelName)
	}
	analyticsHandler := analytics.NewHandler(analyticsService)
	analytics.RegisterRoutes(protectedCatalogue, analyticsHandler)

	whatsappRepo := whatsapp.NewRepository(db)
	whatsappService := whatsapp.NewService(whatsappRepo)
	// Credentials must never be stored in clear text. Startup validation has
	// already parsed the key, so a failure here means the process must not
	// continue serving requests.
	encryptor, err := crypto.NewFromKeyString(cfg.CredentialEncryptionKey)
	if err != nil {
		return fmt.Errorf("initialize credential encryptor: %w", err)
	}
	whatsappService.SetEncryptor(encryptor)
	deliveryHubService.SetEncryptor(encryptor)
	// Rider chat rides the store's own WhatsApp number. The adapter keeps the
	// WhatsApp provider behind one interface, so tests can use a stub.
	deliveryService.SetMessenger(deliveries.NewWhatsAppRiderMessenger(whatsappService))
	whatsappService.SetLogger(logger)
	migrated, err := crypto.MigratePlaintextCredentials(context.Background(), db, encryptor)
	if err != nil {
		logger.Warn("credential encryption migration warning", "error", err)
	} else if migrated > 0 {
		logger.Info("migrated plaintext credentials to encrypted storage", "count", migrated)
	}
	whatsappHandler := whatsapp.NewHandler(whatsappService)
	// The manual Meta connection is developer tooling: it resolves the
	// signed-in account through the users repository and only the developer
	// account may use it.
	whatsappHandler.SetDeveloperAccess(users)
	whatsapp.RegisterProtectedRoutes(protectedCatalogue.Group("/integrations/whatsapp"), whatsappHandler)
	whatsapp.RegisterPublicRoutes(api.Group("/integrations/whatsapp"), whatsappHandler)
	whatsapp.RegisterMetaDeletionRoutes(api.Group("/integrations/meta"), whatsappHandler)

	whatsappService.SetMetaConfig(
		cfg.MetaAppSecret,
		cfg.MetaWhatsAppVerifyToken,
		cfg.MetaGraphVersion,
		cfg.MetaWhatsAppBusinessID,
		cfg.PublicAPIBaseURL,
	)
	whatsappService.SetMetaApp(cfg.MetaAppID, cfg.MetaEmbeddedSignupConfigID)
	whatsappService.SetPublicWebURL(cfg.PublicWebURL)
	go refreshMetaTokens(whatsappService, logger)
	metaDeletionCtx, stopMetaDeletionWorker := context.WithCancel(context.Background())
	whatsappService.StartMetaDeletionWorker(metaDeletionCtx, 15*time.Second)
	app.Hooks().OnPreShutdown(func() error {
		stopMetaDeletionWorker()
		return nil
	})
	if mediaStore != nil {
		whatsappService.SetMediaStore(mediaStore)
	}
	if cfg.MetaWhatsAppToken != "" && cfg.MetaWhatsAppPhoneNumberID != "" {
		// Connecting talks to Meta, so it runs after the routes are live and
		// never blocks startup.
		go connectMetaTestNumber(whatsappService, whatsappRepo, cfg, logger)
	} else {
		logger.Info("meta whatsapp not configured",
			"hint", "set META_WHATSAPP_TOKEN and META_WHATSAPP_PHONE_NUMBER_ID to attach a Meta test number",
		)
	}
	logger.Info("meta whatsapp webhook ready",
		"path", "/api/v1/integrations/whatsapp/webhook/meta",
		"verify_token_configured", cfg.MetaWhatsAppVerifyToken != "",
		"app_secret_configured", cfg.MetaAppSecret != "",
		"public_base_url", cfg.PublicAPIBaseURL,
	)

	conversationRepo := conversations.NewRepository(db)
	conversationService := conversations.NewService(conversationRepo, customerRepo, whatsappService)
	if len(cfg.CORSAllowedOrigins) > 0 {
		conversationService.SetPublicWebURL(cfg.CORSAllowedOrigins[0])
	}
	// Signed customer order-page links (status messages, tracking replies and
	// progress posts) are signed with the same secret as API tokens.
	conversationService.SetOrderLinkSecret(cfg.JWTSecret)
	conversationService.SetWhatsAppTemplates(cfg.MetaTemplateOrderConfirmed, cfg.MetaTemplateDeliveryUpdate, cfg.MetaTemplatePaymentReminder, cfg.MetaTemplateAbandonedCart)
	conversationService.SetConversationCoalesceWindow(cfg.ConversationCoalesce)
	if draftProvider != nil {
		conversationService.SetConversationSummarizer(conversations.NewGeminiConversationSummarizer(draftProvider))
	}
	conversationHandler := conversations.NewHandler(conversationService)
	conversationHandler.SetMediaStore(mediaStore)
	conversationHandler.SetSecureCookies(cfg.Environment == "production")
	conversations.RegisterRoutes(protectedCatalogue, conversationHandler)
	conversations.RegisterPublicRoutes(api, conversationHandler)

	wallets.PaystackBaseURL = cfg.PaystackBaseURL
	wallets.DPOPayURL = cfg.DPOPayURL
	paystackGateway := wallets.NewPaystackGateway(cfg.PaystackSecretKey)
	dpoGateway := wallets.NewDPOGateway(cfg.DPOCompanyToken, cfg.DPOServiceType, cfg.DPOBaseURL)
	walletService := wallets.NewService(
		walletRepo,
		paystackGateway,
		mailSender,
		wallets.Config{
			Currency:        "NGN",
			MinFundingMinor: cfg.WalletMinFundingMinor,
			AlertEmail:      cfg.WalletAlertEmail,
			CallbackURL:     cfg.WalletCallbackURL,
			IntentTTL:       cfg.WalletIntentTTL,
		},
		logger,
	)
	gatewayRouter := wallets.NewGatewayRouter(paystackGateway, dpoGateway)
	walletService.UseGatewayRouter(gatewayRouter)
	walletHandler := wallets.NewHandler(walletService)
	wallets.RegisterProtectedRoutes(protectedCatalogue, walletHandler)
	wallets.RegisterPublicRoutes(api, walletHandler)

	// Rider pings: Termii voice calls and the store-wallet debit are optional.
	// Without a key the call ping explains how to enable it and the screen
	// keeps the phone link. Receipts from WhatsApp feed each ping's status.
	deliveryService.SetVoiceCaller(deliveries.NewTermiiCaller(cfg.TermiiAPIKey, cfg.TermiiBaseURL))
	deliveryService.SetWalletCharger(walletService, cfg.TermiiVoicePriceMinor)
	whatsappService.SetStatusHook(func(ctx context.Context, providerMessageID, status, failure string) error {
		return deliveryService.RecordPingStatus(ctx, providerMessageID, status, failure)
	})

	billingService.ConfigureSubscriptionCheckout(gatewayRouter, cfg.SubscriptionCallbackURL)
	walletService.SetPaymentFallback(func(ctx context.Context, provider, reference string) error {
		_, err := billingService.VerifySubscriptionCheckoutByReference(ctx, reference)
		return err
	})
	billingHandler := billing.NewHandler(billingService)
	billingHandler.SetWalletService(walletService)

	staffFrontendURL := cfg.PublicWebURL
	staffHandler := staff.NewHandler(staff.New(
		staff.NewRepository(db),
		billingService,
		mailSender,
		businesses,
		staff.Config{FrontendURL: staffFrontendURL},
	))
	staff.RegisterRoutes(protectedCatalogue, staffHandler)
	staff.RegisterAccountRoutes(
		api,
		staffHandler,
		middleware.Authenticate(authService),
		middleware.OptionalAuthenticate(authService),
		authService,
	)
	catalogueDrafter.SetUsageMeter(billingService)
	if whatsappService != nil {
		whatsappService.SetDeliveryUsageHook(billingService.RecordWhatsAppDelivery)
	}
	billing.RegisterPublicRoutes(api, billingHandler)
	billing.RegisterMerchantRoutes(protectedCatalogue, billingHandler)
	billing.RegisterAdminRoutes(
		api,
		billingHandler,
		middleware.Authenticate(authService),
		middleware.RequirePlatformAdmin(billingService),
	)
	if err := billingRepo.BootstrapAdmins(context.Background(), cfg.PlatformAdminEmails); err != nil {
		logger.Warn("could not bootstrap platform admins", "error", err)
	}
	billingCtx, stopBilling := context.WithCancel(context.Background())
	billingService.StartMaintenance(billingCtx, time.Minute)
	app.Hooks().OnPreShutdown(func() error {
		stopBilling()
		return nil
	})
	walletJanitorCtx, stopWalletJanitor := context.WithCancel(context.Background())
	walletService.StartFundingJanitor(walletJanitorCtx, cfg.WalletJanitorInterval)
	app.Hooks().OnPreShutdown(func() error {
		stopWalletJanitor()
		return nil
	})
	deletionCtx, stopDeletionFinalizer := context.WithCancel(context.Background())
	businesses.StartDeletionFinalizer(deletionCtx, time.Minute)
	app.Hooks().OnPreShutdown(func() error {
		stopDeletionFinalizer()
		return nil
	})
	logger.Info("wallet routes registered",
		"payments_configured", cfg.PaystackSecretKey != "",
		"intent_ttl", cfg.WalletIntentTTL.String(),
		"janitor_interval", cfg.WalletJanitorInterval.String(),
	)

	workflowRepo := workflows.NewRepository(db)
	emailNotifier := workflows.EmailNotifier{Sender: mailSender, UsageHook: func(ctx context.Context, businessID uuid.UUID, providerMessageID string, occurredAt time.Time) error {
		return billingService.RecordEmailDelivery(ctx, businessID, "brevo", providerMessageID, occurredAt)
	}}
	workflowNotifier := workflows.ChannelNotifier{
		"whatsapp": workflows.WhatsAppNotifier{Service: whatsappService},
		"email":    emailNotifier,
	}
	workflowDeps := workflows.NewDBDeps(db, workflowNotifier, walletService)
	workflowDeps.SetBilling(billingService)
	workflowDeps.SetDeliveryAssigner(deliveryService)
	workflowService := workflows.NewService(
		workflowRepo,
		users,
		workflowDeps,
		logger.With("module", "workflows"),
	)
	workflowService.SetExecutionUsageHook(billingService.RecordWorkflowExecution)
	workflowService.SetWorkerCount(cfg.WorkflowWorkers)
	// Carriers post shipment status here; without a public origin Terminal
	// Africa cannot be subscribed, so activation logs the gap instead of failing.
	workflowService.SetPublicBaseURL(cfg.PublicAPIBaseURL)
	workflowHandler := workflows.NewHandler(workflowService)
	workflows.RegisterRoutes(protectedCatalogue, workflowHandler)
	workflows.RegisterShippingRoutes(protectedCatalogue, workflowHandler)
	workflows.RegisterDeliveryWebhookRoutes(api, workflowHandler)

	storeBaseURL := cfg.PublicWebURL
	emailStudio := emailstudio.NewService(
		emailstudio.NewRepository(db),
		mailSender,
		billingService,
		logger.With("module", "emailstudio"),
		emailstudio.Config{
			Provider:        cfg.MailProvider,
			Live:            cfg.MailSendLive,
			DefaultFrom:     cfg.MailFrom,
			DefaultFromName: cfg.MailFromName,
			StoreBaseURL:    storeBaseURL,
		},
	)
	// Sender and domain management is provider-specific; without a management
	// API (the demo sender) the settings page keeps the platform address only.
	if cfg.MailProvider == "brevo" && strings.TrimSpace(cfg.BrevoAPIKey) != "" {
		emailStudio.SetSenderDirectory(email.NewBrevoDirectory(cfg.BrevoAPIKey))
	}
	// AI import drafts ride the same provider as product drafts, so a deployment
	// configures one AI vendor and both features follow it.
	importDrafter := emailstudio.NewImportDrafter(draftProvider)
	importDrafter.SetUsageMeter(billingService)
	emailStudio.SetImportDrafter(importDrafter)
	emailStudio.SetUserEmailResolver(func(ctx context.Context, userID uuid.UUID) (string, error) {
		user, err := users.ByID(ctx, userID)
		if err != nil {
			return "", err
		}
		return user.Email, nil
	})
	emailstudio.RegisterRoutes(protectedCatalogue, emailstudio.NewHandler(emailStudio))
	// Durable downstream jobs are created in the same transaction as source
	// event completion. The old in-memory queues are no longer the source of truth.
	assistantSink := assistant.NewSink(
		conversationService.AssistantStore(),
		draftProvider,
		billingService,
		logger.With("module", "assistant"),
		assistant.Config{
			ConversationWorkers:   cfg.ConversationWorkers,
			ClaimBatch:            cfg.ConversationClaimBatch,
			MaxBatch:              cfg.ConversationMaxBatch,
			MaxTurnAttempts:       cfg.ConversationMaxAttempts,
			CoalesceWindow:        cfg.ConversationCoalesce,
			TurnLease:             cfg.ConversationLease,
			LeaseRenewInterval:    cfg.ConversationLeaseRenewInterval,
			OutboundWorkers:       cfg.OutboundWorkers,
			OutboundMaxAttempts:   cfg.OutboundMaxAttempts,
			WhatsAppRatePerSecond: cfg.WhatsAppRatePerSecond,
		},
	)
	assistantSink.SetMediaResolver(func(ctx context.Context, businessID, conversationID, connectionID uuid.UUID, providerMessageID, providerMediaID, mediaKind, mediaURL, mimeType string) (*assistant.ResolvedMedia, error) {
		publicURL, resolvedMIME, err := whatsappService.ResolveInboundMedia(ctx, connectionID, providerMediaID, mediaKind, mediaURL, mimeType)
		if err != nil {
			return nil, err
		}
		resolved := &assistant.ResolvedMedia{MIME: resolvedMIME, URL: publicURL}
		if strings.HasPrefix(strings.ToLower(resolvedMIME), "audio/") {
			resp, err := http.Get(publicURL)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return nil, fmt.Errorf("stored audio fetch failed (status %d)", resp.StatusCode)
			}
			data, err := io.ReadAll(io.LimitReader(resp.Body, 25<<20))
			if err != nil {
				return nil, err
			}
			resolved.Data = data
		}
		return resolved, nil
	})
	workflowService.SetDurableJobProvider(func(eventType string, payload map[string]any) []workflows.BackgroundJobSpec {
		copyPayload := make(map[string]any, len(payload)+1)
		for key, value := range payload {
			copyPayload[key] = value
		}
		copyPayload["_background_event_type"] = eventType
		raw, _ := json.Marshal(copyPayload)
		sum := sha256.Sum256(raw)
		suffix := hex.EncodeToString(sum[:])
		specs := make([]workflows.BackgroundJobSpec, 0, 2)
		if eventType == "message.received" {
			// AI replies are no longer per-message jobs. The durable conversation
			// pipeline claims conversations and coalesces bursts into turns.
			// Schedule a summary only when enough new messages have accumulated
			// since the last watermark. Bucket the idempotency key by hour so a
			// burst does not create one job per message.
			bizIDStr, _ := copyPayload["business_id"].(string)
			convID := ""
			summaryBucket := ""
			if msg, ok := copyPayload["message"].(map[string]any); ok {
				convID, _ = msg["conversation_id"].(string)
				if v, ok := msg["received_at"]; ok {
					summaryBucket = fmt.Sprintf("%v", v)
				}
			}
			if len(summaryBucket) > 13 {
				summaryBucket = summaryBucket[:13]
			}
			if convID != "" && bizIDStr != "" {
				if bizID, err := uuid.Parse(bizIDStr); err == nil {
					if convUUID, err := uuid.Parse(convID); err == nil {
						if conversationService.SummaryDue(context.Background(), bizID, convUUID) {
							summaryKey := "conversation:summary:" + convID + ":" + summaryBucket
							specs = append(specs, workflows.BackgroundJobSpec{
								Kind:           "conversation.summary",
								Payload:        models.JSONB(raw),
								IdempotencyKey: summaryKey,
								MaxAttempts:    5,
							})
						}
					}
				}
			}
		}
		if eventType == "order.paid" {
			specs = append(specs, workflows.BackgroundJobSpec{
				Kind:           "assistant.paid_order",
				Payload:        models.JSONB(raw),
				IdempotencyKey: "assistant:paid:" + suffix,
				MaxAttempts:    5,
			})
		}
		if _, ok := emailstudio.EventDefinitionForOutbox(eventType); ok {
			specs = append(specs, workflows.BackgroundJobSpec{
				Kind:           "email.send",
				Payload:        models.JSONB(raw),
				IdempotencyKey: "email:" + eventType + ":" + suffix,
				MaxAttempts:    5,
			})
		}
		return specs
	})
	workflowService.SetBackgroundJobHandler("assistant.paid_order", func(ctx context.Context, job workflows.BackgroundJob) error {
		payload := make(map[string]any)
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return fmt.Errorf("decode paid-order assistant job: %w", err)
		}
		return assistantSink.HandleBackgroundJob(ctx, job.BusinessID, payload)
	})
	workflowService.SetBackgroundJobHandler("conversation.summary", func(ctx context.Context, job workflows.BackgroundJob) error {
		payload := make(map[string]any)
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return fmt.Errorf("decode conversation summary job: %w", err)
		}
		msg, _ := payload["message"].(map[string]any)
		convIDStr, _ := msg["conversation_id"].(string)
		convID, err := uuid.Parse(convIDStr)
		if err != nil {
			return fmt.Errorf("invalid conversation id: %w", err)
		}
		return conversationService.SummarizeConversation(ctx, job.BusinessID, convID)
	})
	workflowService.SetBackgroundJobHandler("workflow.resume", func(ctx context.Context, job workflows.BackgroundJob) error {
		payload := make(map[string]any)
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return fmt.Errorf("decode workflow resume job: %w", err)
		}
		executionIDText, _ := payload["execution_id"].(string)
		executionID, err := uuid.Parse(executionIDText)
		if err != nil {
			return fmt.Errorf("invalid workflow execution id: %w", err)
		}
		resumeNodeID, _ := payload["resume_node_id"].(string)
		return workflowService.ResumeWaitingExecution(ctx, job.BusinessID, executionID, resumeNodeID)
	})
	workflowService.SetBackgroundJobHandler("email.send", func(ctx context.Context, job workflows.BackgroundJob) error {
		payload := make(map[string]any)
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return fmt.Errorf("decode email job: %w", err)
		}
		eventType, _ := payload["_background_event_type"].(string)
		return emailStudio.HandleBackgroundJob(ctx, job.BusinessID, eventType, payload)
	})
	orderService.SetLogger(logger.With("module", "orders"))
	orderService.SetEventSink(workflowService)
	orderService.SetStockDeductor(catalogueService)
	catalogueService.SetEventSink(workflowService)
	customerService.SetEventSink(workflowService)
	conversationService.SetEventSink(workflowService)
	dispatcherCtx, stopDispatcher := context.WithCancel(context.Background())
	// Tests build the router with a nil or real database to exercise handlers.
	// Do not start polling workers in that mode: they would fight the test's own
	// data and panic when the database is nil.
	startBackground := db != nil && !strings.EqualFold(cfg.Environment, "test")
	workflowService.SetBackgroundJobWorkers("assistant.reply", 8)
	workflowService.SetBackgroundJobWorkers("assistant.paid_order", 8)
	workflowService.SetBackgroundJobWorkers("conversation.summary", 2)
	workflowService.SetBackgroundJobWorkers("email.send", 4)
	if startBackground {
		providerGate.StartReservationJanitor(dispatcherCtx, 30*time.Second)
		workflowService.StartDispatcher(dispatcherCtx, 2*time.Second)
		// Durable conversation pipeline: conversation-keyed AI turn workers and a
		// separate outbound WhatsApp delivery worker pool. Both poll PostgreSQL,
		// so a restart or crash recovers unfinished work.
		// Durable jobs survive API restarts and are claimed with PostgreSQL leases.
		// Each kind gets its own worker pool so slow AI replies cannot block
		// paid-order confirmation, conversation summaries or email sends.
		workflowService.StartBackgroundWorkers(dispatcherCtx, time.Second)
		assistantSink.StartPipeline(dispatcherCtx)
		// Template sweeps remind quiet carts and unpaid orders hourly. The
		// fallback itself (131047 -> template) needs no schedule; it runs inside
		// every customer send.
		conversationService.StartTemplateSchedules(dispatcherCtx)
		// Release stock held by unpaid orders after the reservation window and send
		// one low-stock reminder per variant per day.
		go func() {
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-dispatcherCtx.Done():
					return
				case <-ticker.C:
					cutoff := time.Now().UTC().Add(-orders.StockReservationTTL)
					if released, err := orderService.ReleaseExpiredStockReservations(dispatcherCtx, cutoff); err != nil {
						logger.Warn("expired stock reservations sweep failed", "module", "orders", "error", err)
					} else if released > 0 {
						logger.Info("released expired stock reservations", "module", "orders", "orders", released)
					}
					if err := catalogueService.SendLowStockReminders(dispatcherCtx); err != nil {
						logger.Warn("low-stock reminder sweep failed", "module", "catalogue", "error", err)
					}
				}
			}
		}()
	}
	app.Hooks().OnPreShutdown(func() error {
		stopDispatcher()
		return nil
	})
	logger.Info("workflow engine routes registered")

	automationsRepo := automations.NewRepository(db)
	automationsService := automations.NewService(automationsRepo)
	// Merchant store checkout calls Paystack directly; keep the API root in one
	// place so a sandbox or mock can stand in for tests.
	if base := strings.TrimSpace(cfg.PaystackBaseURL); base != "" {
		automations.PaystackStoreBaseURL = base
	}
	automationsService.SetBankDirectory(automations.NewPaystackBankDirectory(cfg.PaystackSecretKey, cfg.PaystackBaseURL))
	automationsService.SetOrderPaidHook(func(ctx context.Context, businessID uuid.UUID, reference string, amountMinor int64, currency string) error {
		order, err := orderService.MarkPaidByReferenceAmountCurrency(ctx, businessID, reference, amountMinor, currency)
		if err != nil {
			return err
		}
		if order != nil {
			if err := conversationService.ConfirmPaidOrder(ctx, businessID, order.ID); err != nil {
				return err
			}
		}
		return nil
	})
	// The AI assistant turns a conversation cart into a real WhatsApp order,
	// prices delivery from the store's zones, sends the Mapbox address page and
	// then bank transfer or PayConnect instructions using the same services as
	// the API. All of them are resolved lazily per assistant job.
	conversationService.SetAssistantCheckout(orderService, automationsService, deliveryService)
	// Automatic delivery updates go straight into the customer's WhatsApp
	// conversation with no model call. The deterministic client id keeps a
	// retried status change from posting twice.
	deliveryService.SetCustomerNotifier(conversationService)
	// Progress post: the media lives on the order page, the customer gets a
	// WhatsApp message with the page link.
	orderService.SetProgressNotifier(conversationService)
	conversationService.SetCustomerAddresses(customerService)
	conversationService.SetDeliveryHubQuote(deliveryHubService)
	// Discounts go through the same policy engine the dashboard configures, so
	// the assistant can only concede what the store allows.
	conversationService.SetPricing(conversations.NewPricingGateway(pricingService))
	automationsHandler := automations.NewHandler(automationsService)
	automations.RegisterRoutes(protectedCatalogue, automationsHandler)
	automations.RegisterPublicRoutes(api, automationsHandler)

	// Inbound WhatsApp messages are saved to the conversation, then emitted as
	// a message.received automation event so a workflow can answer the reply.
	ingestInboundWhatsApp := func(ctx context.Context, msg *whatsapp.NormalizedInboundMessage) error {
		// Workspaces that are suspended, closed or pending deletion must not
		// process new customer messages. Acknowledge the webhook and stop.
		if msg.BusinessID == uuid.Nil {
			return nil
		}
		var businessStatus models.BusinessStatus
		if err := db.WithContext(ctx).Model(&models.Business{}).
			Select("status").Where("id = ?", msg.BusinessID).Take(&businessStatus).Error; err != nil || businessStatus != models.BusinessStatusActive {
			logger.Info("inbound message ignored: workspace is not active", "business_id", msg.BusinessID)
			return nil
		}
		// A registered rider who taps a status button is answered by the rider
		// flow. Every other message keeps the customer path unchanged.
		if msg.BusinessID != uuid.Nil {
			if handled, err := deliveryService.HandleRiderInbound(ctx, msg.BusinessID, msg.From, msg.Text); err != nil {
				logger.Warn("rider inbound message failed", "error", err, "business_id", msg.BusinessID)
			} else if handled {
				return nil
			}
		}
		var connectionID *uuid.UUID
		if msg.ConnectionID != uuid.Nil {
			connectionID = &msg.ConnectionID
		}
		saved, err := conversationService.HandleInboundWhatsApp(
			ctx,
			msg.BusinessID,
			connectionID,
			msg.From,
			msg.Text,
			msg.MediaURL,
			msg.MediaType,
			msg.ProviderMessageID,
		)
		if err != nil {
			return err
		}
		message := map[string]any{
			"text": msg.Text, "from": msg.From,
			"provider_message_id": msg.ProviderMessageID,
			"media_type":          msg.MediaType, "media_url": msg.MediaURL,
			"provider_media_id": msg.ProviderMediaID,
			"mime_type":         msg.MIMEType,
			"filename":          msg.Filename,
			"caption":           msg.Caption,
			"voice_note":        msg.VoiceNote,
			"connection_id":     msg.ConnectionID.String(),
			"received_at":       msg.ReceivedAt,
		}
		if saved != nil {
			message["conversation_id"] = saved.ConversationID.String()
		}
		return nil
	}
	whatsappService.SetInboundHook(ingestInboundWhatsApp)
	if startBackground {
		whatsappService.StartInboundRecovery(dispatcherCtx, time.Second)
	}
	if !strings.EqualFold(cfg.Environment, "production") {
		processPending := func(ctx context.Context) (int, error) {
			return workflowService.ProcessPendingEvents(ctx, 25)
		}
		registerDevWhatsAppInbound(app, ingestInboundWhatsApp, processPending, logger)
		registerDevWhatsAppSandbox(app, devWhatsAppSandboxDeps{
			db:            db,
			conversations: conversationService,
			ingest:        ingestInboundWhatsApp,
			process:       processPending,
			drain:         assistantSink.Drain,
			aiAvailable:   assistantSink.Available(),
			aiProvider:    aiProviderName,
			aiModel:       aiModelName,
			logger:        logger,
		})
	}

	userHandler := userhandler.New(userservice.New(users))
	protectedUsers := api.Group("/users", middleware.Authenticate(authService))
	userhandler.RegisterRoutes(protectedUsers, userHandler)
	logger.Info("authentication and business routes registered")
	return nil
}

// businessPermissionForRoute maps a workspace URL and method to the fine
// grained permission that guards it. Unknown areas stay available to any
// active member; access is still resolved from live membership, never from the
// session token.
func businessPermissionForRoute(method, path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	businessIndex := -1
	for index, part := range parts {
		if part == "businesses" {
			businessIndex = index
			break
		}
	}
	if businessIndex < 0 || len(parts) <= businessIndex+2 {
		return ""
	}
	read := method == "GET" || method == "HEAD"
	area := parts[businessIndex+2]
	switch area {
	case "staff":
		if read {
			return "staff:read"
		}
		if strings.Contains(path, "/invitations") {
			return "staff:invite"
		}
		return "staff:manage"
	case "jobs":
		return ""
	case "products", "categories", "variants", "imports", "pricing", "uploads":
		if read {
			return "catalogue:read"
		}
		return "catalogue:write"
	case "customers", "customer-addresses":
		if read {
			return "sales:read"
		}
		return "sales:write"
	case "orders", "shipping", "deliveries":
		if read {
			return "sales:read"
		}
		return "sales:write"
	case "conversations", "integrations":
		if read {
			return "support:read"
		}
		return "support:write"
	case "automations", "workflows", "emails":
		return "channels:manage"
	case "billing", "payments", "wallet", "subscriptions":
		if read {
			return "finance:read"
		}
		if area == "subscriptions" || strings.Contains(path, "/subscriptions") {
			return "billing:manage"
		}
		return "finance:write"
	case "analytics", "reports":
		return "finance:read"
	case "settings":
		return "business:settings"
	default:
		return ""
	}
}

// connectMetaTestNumber attaches the Meta test number from env to a business,
// so running the API with four values copied from Meta is enough to receive
// real WhatsApp messages end to end.
// refreshMetaTokens renews merchant business tokens before they expire. Meta
// still requires a fresh Embedded Signup when a token has already lapsed, so
// failures only mark the connection for reconnect instead of retrying forever.
func refreshMetaTokens(service *whatsapp.Service, logger *slog.Logger) {
	time.Sleep(30 * time.Second)
	for {
		refreshed, failed := service.RefreshExpiringMetaTokens(context.Background())
		if refreshed > 0 || failed > 0 {
			logger.Info("meta token maintenance", "refreshed", refreshed, "failed", failed)
		}
		// Same pass, low cost: create any missing Biztika templates. This
		// heals stores connected before auto-create existed.
		service.EnsureTemplatesForAllConnections(context.Background())
		time.Sleep(6 * time.Hour)
	}
}

func connectMetaTestNumber(
	service *whatsapp.Service,
	repo *whatsapp.GormRepository,
	cfg *config.Config,
	logger *slog.Logger,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	businessID, err := uuid.Parse(strings.TrimSpace(cfg.MetaWhatsAppBusinessID))
	if err != nil || businessID == uuid.Nil {
		if strings.EqualFold(cfg.Environment, "production") {
			logger.Warn("meta whatsapp auto-connect skipped",
				"reason", "META_WHATSAPP_BUSINESS_ID is required in production",
			)
			return
		}
		businessID, err = repo.FirstBusinessID(ctx)
		if err != nil || businessID == uuid.Nil {
			logger.Warn("meta whatsapp auto-connect skipped",
				"reason", "META_WHATSAPP_BUSINESS_ID is unset and no business exists to attach the test number",
			)
			return
		}
		logger.Info("meta whatsapp auto-connect using oldest business", "business_id", businessID)
	}

	response, err := service.ConnectMeta(ctx, whatsapp.ConnectMetaRequest{
		BusinessID:    businessID,
		PhoneNumberID: cfg.MetaWhatsAppPhoneNumberID,
		AccessToken:   cfg.MetaWhatsAppToken,
		DisplayName:   cfg.MetaWhatsAppDisplayName,
	})
	if err != nil {
		logger.Warn("meta whatsapp auto-connect failed", "error", err)
		return
	}

	logger.Info("meta whatsapp connected",
		"business_id", response.BusinessID,
		"phone_number", response.PhoneNumber,
		"phone_number_id", response.PhoneNumberID,
		"webhook_url", response.WebhookURL,
	)
}

// registerDevMailOutbox exposes the captured development mail so a live test
// can assert what the app would have emailed.
func registerDevMailOutbox(app *fiber.App, sender *email.DemoSender, logger *slog.Logger) {
	// Development-only preview of every email template with sample data.
	// This sender only exists outside production, so this page cannot
	// exist on a production server.
	app.Get("/dev/email-preview", func(c fiber.Ctx) error {
		return c.Type("html").SendString(devEmailPreviewPage())
	})
	app.Get("/dev/mail", func(c fiber.Ctx) error {
		messages := sender.Messages()
		return c.JSON(fiber.Map{"messages": messages, "total": len(messages)})
	})
	app.Delete("/dev/mail", func(c fiber.Ctx) error {
		sender.Clear()
		return c.SendStatus(http.StatusNoContent)
	})
	logger.Warn("development mail outbox exposed", "path", "/dev/mail", "reason", "MAIL_PROVIDER is demo")
}

// registerDevWhatsAppInbound simulates a Meta webhook delivery so the
// conversational flow can be replayed without waiting on a phone. It is only
// registered outside production.
func registerDevWhatsAppInbound(
	app *fiber.App,
	ingest func(context.Context, *whatsapp.NormalizedInboundMessage) error,
	process func(context.Context) (int, error),
	logger *slog.Logger,
) {
	app.Post("/dev/whatsapp/inbound", func(c fiber.Ctx) error {
		var in struct {
			BusinessID string `json:"business_id"`
			From       string `json:"from"`
			Text       string `json:"text"`
		}
		if err := c.Bind().JSON(&in); err != nil {
			return fiber.NewError(http.StatusBadRequest, "invalid request body")
		}
		businessID, err := uuid.Parse(strings.TrimSpace(in.BusinessID))
		if err != nil {
			return fiber.NewError(http.StatusBadRequest, "business_id must be a UUID")
		}
		if strings.TrimSpace(in.From) == "" || strings.TrimSpace(in.Text) == "" {
			return fiber.NewError(http.StatusBadRequest, "from and text are required")
		}
		msg := &whatsapp.NormalizedInboundMessage{
			BusinessID: businessID, From: strings.TrimSpace(in.From), Text: strings.TrimSpace(in.Text),
			ProviderMessageID: "dev-" + uuid.NewString(), Direction: "inbound", ReceivedAt: time.Now().UTC(),
		}
		ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
		defer cancel()
		if err := ingest(ctx, msg); err != nil {
			return fiber.NewError(http.StatusBadGateway, err.Error())
		}
		processed, err := process(ctx)
		if err != nil {
			return fiber.NewError(http.StatusInternalServerError, err.Error())
		}
		return c.Status(http.StatusAccepted).JSON(fiber.Map{
			"accepted": true, "processed": processed, "provider_message_id": msg.ProviderMessageID,
		})
	})
	logger.Warn("development WhatsApp inbound simulator exposed", "path", "/dev/whatsapp/inbound")
}

// newMailSender selects the provider transport. The provider is swappable
// (Brevo today, Mailtrap or another platform later) because modules only ever
// see email.Sender, not the transport itself.
func newMailSender(cfg *config.Config, logger *slog.Logger) (email.Transport, error) {
	provider := cfg.MailProvider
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

// devEmailPreviewPage renders every email template sample with sample data
// for visual review. It is only reachable through the development mail
// outbox route, which production never registers.
func devEmailPreviewPage() string {
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>Email preview (dev)</title><style>body{margin:0;font-family:system-ui,sans-serif;background:#f6f1e8;color:#1c1b19}header{padding:20px 24px}header p{color:#665f54}section{margin:0 auto 40px;max-width:640px;padding:0 12px}h2{font-size:16px}iframe{width:100%;height:640px;border:1px solid #e2d9c8;border-radius:16px;background:#fff}pre{white-space:pre-wrap;background:#fff;border:1px solid #e2d9c8;border-radius:12px;padding:16px;font-size:13px}details{margin-top:8px}</style></head><body>")
	b.WriteString("<header><h1 style=\"font-size:24px;margin:0\">Email preview</h1><p>Development only. Every template rendered with sample data. No email is sent.</p></header>")
	for _, sample := range email.PreviewSamples() {
		b.WriteString("<section><h2>" + sample.Title + " (" + sample.Kind + ")</h2>")
		b.WriteString("<p>Subject: " + sample.Subject + "</p>")
		b.WriteString("<iframe title=\"" + sample.Title + "\" sandbox=\"\" srcdoc=\"" + htmlAttr(sample.HTML) + "\"></iframe>")
		b.WriteString("<details><summary>Plain text</summary><pre>" + htmlText(sample.Text) + "</pre></details>")
		b.WriteString("</section>")
	}
	b.WriteString("</body></html>")
	return b.String()
}

// htmlAttr escapes a value for a double-quoted HTML attribute.
func htmlAttr(value string) string {
	r := strings.NewReplacer("&", "&amp;", "\"", "&quot;", "<", "&lt;", ">", "&gt;")
	return r.Replace(value)
}

// htmlText escapes a value for HTML text content.
func htmlText(value string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(value)
}
