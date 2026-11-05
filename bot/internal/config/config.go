package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	DatabaseURL     string `mapstructure:"DATABASE_URL"`
	RedisURL        string `mapstructure:"REDIS_URL"`
	TelegramToken   string `mapstructure:"TELEGRAM_BOT_TOKEN"`
	TelegramWebhook string `mapstructure:"TELEGRAM_WEBHOOK_URL"`
	// TelegramWebhookSecret is registered with Telegram as the webhook's
	// secret_token and checked on every incoming update.
	//
	// Without it nothing authenticates the webhook: Telegram does not sign the
	// update body, so anyone who knows the URL can POST an update naming an
	// admin's user id and be treated as that admin. The header is the only
	// thing standing between the public internet and a full admin session.
	TelegramWebhookSecret string `mapstructure:"TELEGRAM_WEBHOOK_SECRET"`
	HTTPSMSAPIKey         string `mapstructure:"HTTPSMS_API_KEY"`
	// BulkCSVAPIKey is the API key that owns the saved contact library. The
	// bot's event/send key may belong to a different API user, so this lets the
	// operator point contacts at the library owner without changing sends.
	// Empty falls back to HTTPSMS_API_KEY.
	BulkCSVAPIKey string `mapstructure:"BULK_CSV_API_KEY"`
	HTTPSMSAPIURL string `mapstructure:"HTTPSMS_API_URL"`
	HTTPSMSFrom   string `mapstructure:"HTTPSMS_FROM"`
	// TelegramDailyMax caps outbound direct messages per UTC day. The pacer
	// stops a burst; this stops a run. A default is set because zero means
	// unlimited, and an accidental zero would put the account at risk.
	TelegramDailyMax int `mapstructure:"TELEGRAM_DAILY_MAX"`
	// TelegramBotUsername is the bot's @name (without the @). It is what turns
	// a phone number into a t.me deep link, so without it SMS invites are
	// disabled rather than built from a guessed URL.
	TelegramBotUsername string `mapstructure:"TELEGRAM_BOT_USERNAME"`
	// TelegramInviteCooldownDays is how long the same contact is left alone
	// before another Telegram invite is appended to an SMS. Zero falls back to
	// the 30-day default; a negative value disables invites entirely.
	TelegramInviteCooldownDays int `mapstructure:"TELEGRAM_INVITE_COOLDOWN_DAYS"`
	// TelegramChannelID is the numeric id (-100...) of the channel the bot may
	// post to. A @username is deliberately not accepted: its owner can rename
	// it, which would silently retarget every future post.
	TelegramChannelID int64 `mapstructure:"TELEGRAM_CHANNEL_ID"`
	// ChannelPostingEnabled gates the /channel surface until the bot has been
	// added to a channel as an administrator and the post path has been tested.
	ChannelPostingEnabled bool `mapstructure:"CHANNEL_POSTING_ENABLED"`
	// SenderOrgID is the organisation that owns channel posts.
	// Empty falls back to the oldest active organisation, which is the single
	// operator-owned organisation on a fresh install.
	SenderOrgID string `mapstructure:"SENDER_ORG_ID"`
	// AdminDigestEnabled turns on the in-process daily summary. It is off by
	// default so an unconfigured deployment never messages the operator.
	AdminDigestEnabled bool   `mapstructure:"ADMIN_DIGEST_ENABLED"`
	AdminIDs           string `mapstructure:"ADMIN_TELEGRAM_IDS"`
	// ImporterNudgeDays is how stale an importer's catalogue may get before a
	// nudge is sent. The default is 30; an explicit 0 disables nudges.
	ImporterNudgeDays int `mapstructure:"IMPORTER_NUDGE_DAYS"`
	// ImporterSelfServiceEnabled gates the importer's own menu. Admin-side
	// product management is unaffected.
	ImporterSelfServiceEnabled bool `mapstructure:"IMPORTER_SELF_SERVICE_ENABLED"`
	// EventsQueueUserID is the httpSMS api user the bot authenticates as.
	EventsQueueUserID string `mapstructure:"EVENTS_QUEUE_USER_ID"`
	R2AccountID       string `mapstructure:"R2_ACCOUNT_ID"`
	R2AccessKey       string `mapstructure:"R2_ACCESS_KEY_ID"`
	R2SecretKey       string `mapstructure:"R2_SECRET_ACCESS_KEY"`
	R2Bucket          string `mapstructure:"R2_BUCKET"`
	R2Endpoint        string `mapstructure:"R2_ENDPOINT"`
	R2PublicURL       string `mapstructure:"R2_PUBLIC_URL"`
	TunnelToken       string `mapstructure:"TUNNEL_TOKEN"`
	AppEnv            string `mapstructure:"APP_ENV"`
	LogLevel          string `mapstructure:"LOG_LEVEL"`
	PortAPI           int    `mapstructure:"PORT_API"`
	// InboundSigningKey is the httpSMS webhook SigningKey. Inbound replies are
	// refused without it: the endpoint can change a contact's consent, so an
	// unauthenticated one is an open unsubscribe button.
	InboundSigningKey string `mapstructure:"INBOUND_SIGNING_KEY"`
	PortBot           int    `mapstructure:"PORT_BOT"`
	PortWeb           int    `mapstructure:"PORT_WEB"`
	HostBot           string `mapstructure:"HOST_BOT"`
}

func Load() (*Config, error) {
	v := viper.New()
	if path := resolveEnvFile(); path != "" {
		v.SetConfigFile(path)
	}
	v.SetConfigType("env")
	v.AutomaticEnv()

	// AutomaticEnv alone is not enough: viper only resolves environment
	// variables for keys it knows about. Unmarshal() iterates known keys, so
	// every field must be registered explicitly or it silently stays empty.
	for _, key := range []string{
		"DATABASE_URL",
		"REDIS_URL",
		"TELEGRAM_BOT_TOKEN",
		"TELEGRAM_WEBHOOK_URL",
		"TELEGRAM_WEBHOOK_SECRET",
		"HTTPSMS_API_KEY",
		"BULK_CSV_API_KEY",
		"HTTPSMS_API_URL",
		"HTTPSMS_FROM",
		"ADMIN_TELEGRAM_IDS",
		"R2_ACCOUNT_ID",
		"R2_ACCESS_KEY_ID",
		"R2_SECRET_ACCESS_KEY",
		"R2_BUCKET",
		"R2_ENDPOINT",
		"R2_PUBLIC_URL",
		"TUNNEL_TOKEN",
		"APP_ENV",
		"LOG_LEVEL",
		"PORT_API",
		"INBOUND_SIGNING_KEY",
		"TELEGRAM_DAILY_MAX",
		"TELEGRAM_BOT_USERNAME",
		"TELEGRAM_INVITE_COOLDOWN_DAYS",
		"TELEGRAM_CHANNEL_ID",
		"CHANNEL_POSTING_ENABLED",
		"SENDER_ORG_ID",
		"ADMIN_DIGEST_ENABLED",
		"IMPORTER_NUDGE_DAYS",
		"IMPORTER_SELF_SERVICE_ENABLED",
		"PORT_BOT",
		"PORT_WEB",
		"HOST_BOT",
	} {
		if err := v.BindEnv(key); err != nil {
			return nil, err
		}
	}

	v.SetDefault("APP_ENV", "production")
	v.SetDefault("LOG_LEVEL", "info")
	v.SetDefault("PORT_API", 8000)
	v.SetDefault("PORT_BOT", 18080)
	v.SetDefault("PORT_WEB", 9060)
	v.SetDefault("HOST_BOT", "127.0.0.1")
	v.SetDefault("HTTPSMS_FROM", "")
	v.SetDefault("ADMIN_TELEGRAM_IDS", "")
	v.SetDefault("EVENTS_QUEUE_USER_ID", "system-user-id")

	v.SetDefault("TELEGRAM_DAILY_MAX", 3000)
	v.SetDefault("TELEGRAM_BOT_USERNAME", "")
	v.SetDefault("TELEGRAM_INVITE_COOLDOWN_DAYS", 30)
	v.SetDefault("TELEGRAM_CHANNEL_ID", 0)
	v.SetDefault("CHANNEL_POSTING_ENABLED", false)
	v.SetDefault("SENDER_ORG_ID", "")
	v.SetDefault("ADMIN_DIGEST_ENABLED", false)
	v.SetDefault("IMPORTER_NUDGE_DAYS", 30)
	v.SetDefault("IMPORTER_SELF_SERVICE_ENABLED", true)

	if err := v.ReadInConfig(); err != nil {
		// A missing or unreadable .env is not fatal on its own: AutomaticEnv
		// still resolves everything the platform injects. Only a genuinely
		// absent value is an error, and that is reported below by the required
		// -key check, which produces a better message than a Viper parse error.
		v.SetConfigFile("")
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}

	// TELEGRAM_WEBHOOK_URL is optional: on Render the public hostname is not
	// known until a service exists, so main derives it from RENDER_EXTERNAL_URL.
	required := map[string]string{
		"DATABASE_URL":       cfg.DatabaseURL,
		"REDIS_URL":          cfg.RedisURL,
		"TELEGRAM_BOT_TOKEN": cfg.TelegramToken,
	}

	for key, val := range required {
		if val == "" || val == "YOUR_BOT_TOKEN_HERE" || val == "YOUR_SUPABASE_DB_PASSWORD" {
			return nil, ErrMissingConfig{Key: key}
		}
	}

	return &cfg, nil
}

// ContactsAPIKey returns the key used for saved CSV library calls. A dedicated
// BULK_CSV_API_KEY wins so contacts can belong to a different API user than
// the bot's event queue and SMS sender.
func (c *Config) ContactsAPIKey() string {
	if key := strings.TrimSpace(c.BulkCSVAPIKey); key != "" {
		return key
	}
	return strings.TrimSpace(c.HTTPSMSAPIKey)
}

// ImporterNudgeInterval is the stale-catalogue threshold. Zero disables the
// ticker; the default is 30 days.
func (c *Config) ImporterNudgeInterval() time.Duration {
	if c.ImporterNudgeDays <= 0 {
		return 0
	}
	return time.Duration(c.ImporterNudgeDays) * 24 * time.Hour
}

// InviteCooldown is how long before the same contact may be invited to
// Telegram again. A negative configured value disables invites; zero means the
// default 30 days, because an accidental zero should not turn every SMS into an
// invite.
func (c *Config) InviteCooldown() time.Duration {
	if c.TelegramInviteCooldownDays < 0 {
		return 0
	}
	days := c.TelegramInviteCooldownDays
	if days == 0 {
		days = 30
	}
	return time.Duration(days) * 24 * time.Hour
}

// AdminChatIDs returns the operator Telegram ids used for unsolicited
// notifications. Ordering is irrelevant; invalid entries are ignored the same
// way the authorizer ignores them.
func (c *Config) AdminChatIDs() []int64 {
	ids := []int64{}
	for _, part := range strings.Split(c.AdminIDs, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil && id != 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// resolveEnvFile picks the .env to read. The previous version hardcoded
// "/home/httpsms/.env", so running the binary from anywhere else -- a repo
// checkout, a container with a different layout, a systemd unit without that
// path -- silently loaded nothing and then failed with a confusing
// "missing required config" error instead of saying the file was not found.
//
// Candidates are tried in order and the first regular file wins. Returning ""
// when there is none is deliberate: Load skips SetConfigFile entirely and the
// required-key check then reports "missing required config: DATABASE_URL",
// which names the actual problem. Handing Viper a path that is a directory, or
// a path that does not exist, produces a parse/fs error instead and hides the
// real cause behind a confusing message.
func resolveEnvFile() string {
	candidates := []string{
		os.Getenv("ENV_FILE"), // explicit override
		"/home/httpsms/.env",  // production layout
		".env",                // repo checkout / container workdir
	}

	// Next to the binary, which is where a systemd unit or a packaged release
	// is most likely to keep its configuration.
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), ".env"))
	}

	for _, path := range candidates {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

type ErrMissingConfig struct {
	Key string
}

func (e ErrMissingConfig) Error() string {
	return "missing required config: " + e.Key
}

// GetEnvPath returns the .env that Load actually used, for diagnostics.
func GetEnvPath() string {
	return resolveEnvFile()
}
