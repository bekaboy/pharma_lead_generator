package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/httpsms/telegram-bot/internal/authz"
	"github.com/httpsms/telegram-bot/internal/config"
	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/handlers"
	"github.com/httpsms/telegram-bot/internal/migrations"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

func main() {
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Config error: %v", err)
	}

	// Initialize services
	supabase, err := services.NewSupabaseClient(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("Supabase error: %v", err)
	}
	defer supabase.Close()

	// The bot owns tables the API's automigrate does not create, so apply any
	// outstanding schema migrations before wiring up handlers.
	if err := migrations.Run(context.Background(), supabase.Pool()); err != nil {
		log.Fatalf("migrations: %v", err)
	}

	// Admin authorisation is set up before the bot exists: seeding the staff
	// table must not depend on Telegram being reachable, or a Telegram outage
	// would leave the deployment with no way to administer itself.
	authorizer := authz.New(supabase, authz.ParseIDList(cfg.AdminIDs))
	if err := authorizer.SeedStaff(context.Background()); err != nil {
		log.Printf("could not load the admin list: %v", err)
	}
	if len(authz.ParseIDList(cfg.AdminIDs)) == 0 {
		log.Println("WARNING: ADMIN_TELEGRAM_IDS is not set; admin commands are unavailable")
	}

	httpsms := services.NewHTTPSMSClient(cfg.HTTPSMSAPIURL, cfg.HTTPSMSAPIKey, cfg.HTTPSMSFrom)

	// Redis holds conversation state. If it is unreachable the bot still runs,
	// with state kept in memory instead: losing state on restart is far better
	// than being offline entirely.
	fsmStore, closeStore := newFSMStore(cfg.RedisURL)
	defer closeStore()

	// Initialize FSM manager
	fsmManager := fsm.NewManager(fsmStore)
	if !fsmManager.Shared() {
		log.Println("WARNING: running with in-memory conversation state; " +
			"multi-step flows reset on restart until REDIS_URL is valid")
	}

	listenAddr := net.JoinHostPort(cfg.HostBot, strconv.Itoa(cfg.PortBot))

	// Render assigns the public hostname only after a service exists, and it
	// changes if the service is recreated. A hand-set URL therefore goes stale
	// silently, so prefer Render's authoritative value whenever it is present.
	webhookURL := strings.TrimSpace(cfg.TelegramWebhook)
	if base := strings.TrimRight(os.Getenv("RENDER_EXTERNAL_URL"), "/"); base != "" {
		derived := base + "/telegram/webhook"
		if derived != webhookURL {
			log.Printf("using RENDER_EXTERNAL_URL for webhook (configured value was %q): %s", webhookURL, derived)
		}
		webhookURL = derived
	} else if !strings.HasPrefix(webhookURL, "https://") {
		log.Fatalf("TELEGRAM_WEBHOOK_URL must be an https:// URL and RENDER_EXTERNAL_URL is not set")
	}

	// Create bot
	bot, err := tb.NewBot(tb.Settings{
		Token:  cfg.TelegramToken,
		Poller: &tb.Webhook{Listen: listenAddr, Endpoint: &tb.WebhookEndpoint{PublicURL: webhookURL}},
	})
	if err != nil {
		log.Fatalf("Bot error: %v", err)
	}

	// Middleware must be registered before routes: v4 applies the global
	// chain to handlers at Handle() time. Drop updates with no sender
	// instead of panicking on malformed payloads.
	bot.Use(func(next tb.HandlerFunc) tb.HandlerFunc {
		return func(c tb.Context) error {
			if c.Sender() == nil {
				return nil
			}
			ctx := context.Background()
			ctx = context.WithValue(ctx, "user_id", c.Sender().ID)
			c.Set("ctx", ctx)
			return next(c)
		}
	})

	// Register handlers
	companyHandler := handlers.NewCompanyHandler(bot, supabase, fsmManager)
	promoterHandler := handlers.NewPromoterHandler(bot, supabase, fsmManager, httpsms, cfg.PromoterAllowlist(), *cfg)
	callbackHandler := handlers.NewCallbackHandler(bot, supabase, fsmManager)

	companyHandler.RegisterRoutes()
	promoterHandler.RegisterRoutes()
	callbackHandler.RegisterRoutes()

	// Single owner for free text, dispatched on the active FSM state so both
	// company and promoter flows receive it.
	// Owner self-registration: /register creates a pending org bound to the owner.
	registrationHandler := handlers.NewRegistrationHandler(bot, supabase, fsmManager)
	registrationHandler.RegisterRoutes()

	textRouter := handlers.NewTextRouter(bot, companyHandler, promoterHandler, registrationHandler, fsmManager)
	textRouter.Register()

	adminHandler := handlers.NewAdminHandler(bot, supabase, fsmManager, authorizer)
	adminHandler.RegisterRoutes()

	// Owner-facing product catalogue and submission to the promotional org.
	productHandler := handlers.NewProductHandler(bot, supabase, companyHandler)
	productHandler.RegisterRoutes()

	// Document handler for CSV upload
	bot.Handle(tb.OnDocument, companyHandler.HandleDocument)

	log.Printf("Bot started, webhook %s -> %s", webhookURL, listenAddr)

	// Graceful shutdown
	go func() {
		bot.Start()
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down...")
	bot.Stop()
}

// newFSMStore returns the best available conversation-state backend, preferring
// Redis and degrading to in-process memory when Redis is unusable.
func newFSMStore(redisURL string) (fsm.Store, func()) {
	upstash, err := services.NewUpstashClient(redisURL)
	if err != nil {
		log.Printf("Redis unavailable (%v); falling back to in-memory state", err)
		return fsm.NewMemoryStore(), func() {}
	}
	return upstash, func() { _ = upstash.Close() }
}
