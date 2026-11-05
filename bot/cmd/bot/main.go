package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/httpsms/telegram-bot/internal/authz"
	"github.com/httpsms/telegram-bot/internal/config"
	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/handlers"
	"github.com/httpsms/telegram-bot/internal/migrations"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// updateKind names the update for the dedupe log, so a duplicate can be traced
// to the command that produced it. telebot's Update has no single "type" field,
// so the populated member is inspected.
func updateKind(u tb.Update) string {
	switch {
	case u.Message != nil:
		return "message"
	case u.EditedMessage != nil:
		return "edited_message"
	case u.Callback != nil:
		return "callback_query"
	case u.InlineResult != nil:
		return "inline_result"
	case u.MyChatMember != nil:
		return "my_chat_member"
	default:
		return "other"
	}
}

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

	// The bot and the httpSMS API share a database but nothing seeded the API
	// user; without it every send fails x-api-key auth with 401.
	if err := supabase.EnsureAPIUser(context.Background(), cfg.EventsQueueUserID, cfg.HTTPSMSAPIKey); err != nil {
		log.Printf("WARNING: could not prepare the httpSMS API user: %v", err)
	}

	// Each workspace sends as its own httpSMS user, so every workspace needs a
	// user row and an API key. Creating them here (rather than during the first
	// send) means a missing key is visible at boot. Existing keys are never
	// rotated: Admin A's system-user-api-key must survive untouched.
	if err := supabase.EnsureWorkspaceUsers(context.Background()); err != nil {
		log.Printf("WARNING: could not prepare workspace httpSMS users: %v", err)
	}
	supabase.WarnIfCannotSend(context.Background())

	// Admin authorisation is set up before the bot exists: seeding the staff
	// table must not depend on Telegram being reachable, or a Telegram outage
	// would leave the deployment with no way to administer itself.
	authorizer := authz.New(supabase, authz.ParseIDList(cfg.AdminIDs))
	if err := authorizer.SeedStaff(context.Background()); err != nil {
		log.Printf("could not load the admin list: %v", err)
	}
	// Auto-refresh staff cache every 5 minutes to pick up manual DB changes.
	authorizer.StartAutoRefresh(context.Background())

	// Seed default channel templates for each workspace.
	workspaces, err := supabase.ListWorkspaces(context.Background())
	if err != nil {
		log.Printf("could not list workspaces for template seeding: %v", err)
	} else {
		for _, w := range workspaces {
			if err := supabase.EnsureDefaultTemplates(context.Background(), w.ID, w.OwnerTelegramID); err != nil {
				log.Printf("could not seed templates for workspace %s: %v", w.Name, err)
			}
		}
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
	} else if err := validateWebhookURL(webhookURL); err != nil {
		log.Fatalf("TELEGRAM_WEBHOOK_URL is not usable and RENDER_EXTERNAL_URL is not set: %v", err)
	}

	// The webhook secret is what authenticates an incoming update. Telegram
	// does not sign the body, so without it anyone who knows this URL can post
	// an update naming an admin's user id and be treated as that admin. It is
	// optional only so that the code can be deployed before the variable is
	// set; an unset secret is a hole, not a configuration.
	if cfg.TelegramWebhookSecret == "" {
		log.Printf("WARNING: TELEGRAM_WEBHOOK_SECRET is not set — the webhook accepts " +
			"unauthenticated updates, and anyone who knows the URL can impersonate an admin")
	}

	// Create bot
	bot, err := tb.NewBot(tb.Settings{
		Token: cfg.TelegramToken,
		Poller: &tb.Webhook{
			Listen:      listenAddr,
			SecretToken: cfg.TelegramWebhookSecret,
			// Telegram omits my_chat_member unless it is requested explicitly.
			// Without it the bot never learns that an admin added it to a chat.
			// Keep this to the updates the bot actually handles: a newer Bot API
			// name in telebot's full list could otherwise be rejected here.
			AllowedUpdates: []string{"message", "edited_message", "callback_query", "my_chat_member"},
			Endpoint:       &tb.WebhookEndpoint{PublicURL: webhookURL},
		},
	})
	if err != nil {
		log.Fatalf("Bot error: %v", err)
	}
	// TELEGRAM_BOT_USERNAME is optional: the bot's own identity is the same
	// value and is always available after a successful start.
	if cfg.TelegramBotUsername == "" && bot.Me != nil {
		cfg.TelegramBotUsername = bot.Me.Username
	}

	// The webhook secret is validated by nginx before the request reaches the bot.
	// If TELEGRAM_WEBHOOK_SECRET is not set, nginx allows all requests (the bot
	// logs a warning at startup but cannot enforce auth itself).
	if cfg.TelegramWebhookSecret == "" {
		log.Printf("WARNING: TELEGRAM_WEBHOOK_SECRET is not set — the webhook accepts " +
			"unauthenticated updates, and anyone who knows the URL can impersonate an admin")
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

	// Telegram redelivers any update it does not get a 2xx for within about 60
	// seconds. The send path used to run inside the webhook handler, so a long
	// operation held the request open far past that window and the redelivery
	// ran it a second time.
	//
	// Claiming the update id here, before any handler runs, makes a redelivery
	// a no-op. The claim is recorded even when the handler subsequently fails,
	// which is the right trade: a handler that genuinely threw is retried by
	// the operator, whereas a long-running one must not silently run twice.
	bot.Use(func(next tb.HandlerFunc) tb.HandlerFunc {
		return func(c tb.Context) error {
			raw := c.Update().ID
			if raw == 0 {
				return next(c)
			}
			updateID := int64(raw)

			claimCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			fresh, err := supabase.ClaimTelegramUpdate(claimCtx, updateID, updateKind(c.Update()))
			if err != nil {
				// Fail open: a database hiccup must not make the bot deaf. The
				// cost is a possible duplicate, which is cheaper than dropping
				// every command while the database recovers.
				log.Printf("could not claim update %d, processing anyway: %v", updateID, err)
				return next(c)
			}
			if !fresh {
				log.Printf("ignoring duplicate update %d", updateID)
				return nil
			}

			if err := next(c); err != nil {
				return err
			}
			if err := supabase.MarkTelegramUpdateApplied(claimCtx, updateID); err != nil {
				log.Printf("could not mark update %d applied: %v", updateID, err)
			}
			return nil
		}
	})

	// The direct-message sender, for the Telegram channel. It carries the shared
	// pacer and daily cap, so it is built once.
	telegramSender := services.NewTelegramSender(bot, cfg.TelegramDailyMax)

	// Validate the channel once at boot. An unreachable channel otherwise looks
	// like a silent composer failure at the moment the operator tries to post.
	if cfg.ChannelPostingEnabled {
		if cfg.TelegramChannelID == 0 {
			log.Printf("channel posting enabled: chats register through my_chat_member; TELEGRAM_CHANNEL_ID is not set")
		} else if title, err := telegramSender.ChannelTitle(context.Background(), cfg.TelegramChannelID); err != nil {
			log.Printf("WARNING: legacy channel %d is not reachable: %v", cfg.TelegramChannelID, err)
		} else {
			log.Printf("channel posting enabled: legacy channel %s (%d)", title, cfg.TelegramChannelID)
		}
	}

	// Validate the channel-owning organisation once. A stale id would otherwise
	// fail only when an operator tried to post.
	if id := strings.TrimSpace(cfg.SenderOrgID); id != "" {
		// SENDER_ORG_ID is a single legacy setting, so it belongs to the oldest
		// workspace. Per-workspace channels resolve from the sender's own org.
		ws, wsErr := supabase.DefaultWorkspaceID(context.Background())
		if wsErr != nil {
			log.Printf("WARNING: SENDER_ORG_ID %s cannot be checked: %v", id, wsErr)
		} else if profile, err := supabase.LoadCompanyProfile(context.Background(), ws, id); err != nil {
			log.Printf("WARNING: SENDER_ORG_ID %s cannot be loaded: %v", id, err)
		} else if !services.ValidSenderOrgType(profile.OrgType) {
			log.Printf("WARNING: SENDER_ORG_ID %s has org_type %q; channel posts must be owned by the operator or a distributor", id, profile.OrgType)
		} else {
			log.Printf("channel organisation: %s (%s)", profile.Name, id)
		}
	}

	// File storage for licences and product photos. A failure here is not fatal:
	// the catalogue, imports and contact lists all work without it, so the bot
	// starts and simply refuses uploads with a clear message.
	var r2 *services.R2Client
	if r2Client, err := services.NewR2Client(cfg.R2AccountID, cfg.R2AccessKey,
		cfg.R2SecretKey, cfg.R2Bucket, cfg.R2Endpoint, cfg.R2PublicURL); err != nil {
		log.Printf("WARNING: file storage is unavailable: %v", err)
	} else {
		r2 = r2Client
	}

	// Register handlers
	companyHandler := handlers.NewCompanyHandler(bot, supabase, fsmManager, r2)
	// The wholesaler side is registered before /start's owner so both flows can
	// reuse it: the company handler routes a linked buyer on /start, and the
	// self-link flow continues into the same menu.
	buyerHandler := handlers.NewBuyerHandler(bot, supabase)
	buyerHandler.RegisterRoutes()

	companyHandler.RegisterRoutes()
	companyHandler.WithBuyerHandler(buyerHandler)

	// Single owner for free text, dispatched on the active FSM state.
	// Owner self-registration: /register creates a pending org bound to the owner.
	registrationHandler := handlers.NewRegistrationHandler(bot, supabase, fsmManager)
	registrationHandler.RegisterRoutes()

	// Built before the text router, which dispatches into the admin builders
	// (the guided company setup and product builder) as well as the company
	// flow.
	adminHandler := handlers.NewAdminHandler(bot, supabase, fsmManager, authorizer, r2, *cfg, telegramSender, httpsms)
	// The contact-library client is built per workspace from that workspace's
	// own API key; a single global client would expose one admin's uploaded CSV
	// files to the other.
	adminHandler.RegisterRoutes()
	adminHandler.WithBuyerHandler(buyerHandler)
	// The importer flow reuses the admin product builder, and the builder needs
	// the importer view to return to. Both sides are wired before any update.
	importerHandler := handlers.NewImporterHandler(bot, supabase, adminHandler).
		WithEnabled(cfg.ImporterSelfServiceEnabled)
	adminHandler.WithImporterHandler(importerHandler)
	companyHandler.WithImporterHandler(importerHandler)

	textRouter := handlers.NewTextRouter(bot, companyHandler, registrationHandler, adminHandler, fsmManager)
	textRouter.Register()
	// Bulk catalogue and contact uploads are staged and previewed rather than
	// applied straight through.
	companyHandler.WithImportHandler(adminHandler)

	// The admin handler is constructed before the callback handler because
	// telebot keeps exactly one handler per event: tb.OnCallback is owned here,
	// and the organisation views' inline buttons are dispatched through it.
	callbackHandler := handlers.NewCallbackHandler(bot, supabase, fsmManager, adminHandler, buyerHandler)
	callbackHandler.RegisterRoutes()

	// Owner-facing product catalogue and submission to the promotional org.
	productHandler := handlers.NewProductHandler(bot, supabase, companyHandler)
	productHandler.RegisterRoutes()

	// Document uploads are registered by CompanyHandler.RegisterRoutes, which
	// already binds tb.OnDocument to its HandleDocument. Registering it here
	// as well did nothing useful: telebot stores handlers in a map keyed by
	// event name (bot.go Handle -> b.handlers[end] = ...), so a second
	// registration silently replaces the first rather than chaining to it.
	// That is a trap for the media router, where the ordering would decide
	// whether an uploaded licence or product photo is ever looked at.

	// The command menu, so "/" lists what the bot can do. Nothing set it
	// before, so the operator had to remember every command from a message
	// that had long since scrolled away.
	if err := bot.SetCommands(publicCommands()); err != nil {
		// Not fatal: the bot works, the menu is cosmetic.
		log.Printf("could not publish the command menu: %v", err)
	}

	log.Printf("Bot started, webhook %s -> %s", webhookURL, listenAddr)

	// Graceful shutdown
	go func() {
		bot.Start()
	}()

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()

	// The daily digest runs inside the process because free Render has no cron.
	go adminHandler.StartDigestScheduler(workerCtx)
	go adminHandler.StartNudgeScheduler(workerCtx)

	// The inbound webhook listener records replies and consent withdrawals.
	notifyOwner := adminHandler.InboundNotifier()
	inbound := services.NewInboundServer(supabase, cfg.InboundSigningKey, nil, notifyOwner)
	if cfg.InboundSigningKey == "" {
		log.Println("WARNING: INBOUND_SIGNING_KEY is not set; inbound replies will be refused")
	}
	if err := inbound.Start(); err != nil {
		log.Printf("inbound webhook could not start: %v", err)
	}

	// Telegram update claims are pruned rather than kept forever: update ids
	// increase monotonically, so anything older than the retention window can
	// no longer arrive and the table would otherwise grow without bound.
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			pruneCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if n, err := supabase.PruneTelegramUpdates(pruneCtx, 0); err != nil {
				log.Printf("could not prune telegram update claims: %v", err)
			} else if n > 0 {
				log.Printf("pruned %d stale telegram update claim(s)", n)
			}
			cancel()
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down...")
	bot.Stop()
	cancelWorker()

	// Drain the inbound listener rather than dropping replies mid-flight.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelShutdown()
	if err := inbound.Shutdown(shutdownCtx); err != nil {
		log.Printf("inbound webhook shutdown: %v", err)
	}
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

// validateWebhookURL rejects a webhook URL that would be registered with
// Telegram but never resolve.
//
// A prefix check for "https://" was not enough: the value shipped in
// deploy/.env was "https://httpsms-bot.trycloudflare.com/...", which carries the
// scheme twice. It passed the prefix test, so the bot registered it, and
// Telegram received a host nested inside a path it could not route. The bot
// would then receive nothing, with no error to explain why.
func validateWebhookURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%q is not a valid URL: %w", raw, err)
	}
	if parsed.Scheme != "https" {
		return fmt.Errorf("scheme is %q, want https", parsed.Scheme)
	}
	if parsed.Host == "" {
		return fmt.Errorf("no host; check for a duplicated scheme such as %q", "https://https://host")
	}
	// netloc does not catch the failure above on its own, so check explicitly.
	if strings.Contains(parsed.Host, "://") {
		return fmt.Errorf("host %q contains a scheme; the value looks doubled", parsed.Host)
	}
	return nil
}
