package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	DatabaseURL     string `mapstructure:"DATABASE_URL"`
	RedisURL        string `mapstructure:"REDIS_URL"`
	TelegramToken   string `mapstructure:"TELEGRAM_BOT_TOKEN"`
	TelegramWebhook string `mapstructure:"TELEGRAM_WEBHOOK_URL"`
	HTTPSMSAPIKey   string `mapstructure:"HTTPSMS_API_KEY"`
	HTTPSMSAPIURL   string `mapstructure:"HTTPSMS_API_URL"`
	HTTPSMSFrom     string `mapstructure:"HTTPSMS_FROM"`
	PromoterIDs     string `mapstructure:"PROMOTER_TELEGRAM_IDS"`
	// Outbound SMS pacing. Defaults are applied when unset.
	QueuePerSecond  int    `mapstructure:"SMS_QUEUE_PER_SECOND"`
	QueuePauseEvery int    `mapstructure:"SMS_QUEUE_PAUSE_EVERY"`
	QueuePauseSecs  int    `mapstructure:"SMS_QUEUE_PAUSE_SECONDS"`
	DailyMax        int    `mapstructure:"SMS_DAILY_MAX"`
	QueueWorkers    int    `mapstructure:"SMS_QUEUE_WORKERS"`
	AdminIDs        string `mapstructure:"ADMIN_TELEGRAM_IDS"`
	R2AccountID     string `mapstructure:"R2_ACCOUNT_ID"`
	R2AccessKey     string `mapstructure:"R2_ACCESS_KEY_ID"`
	R2SecretKey     string `mapstructure:"R2_SECRET_ACCESS_KEY"`
	R2Bucket        string `mapstructure:"R2_BUCKET"`
	R2Endpoint      string `mapstructure:"R2_ENDPOINT"`
	R2PublicURL     string `mapstructure:"R2_PUBLIC_URL"`
	TunnelToken     string `mapstructure:"TUNNEL_TOKEN"`
	AppEnv          string `mapstructure:"APP_ENV"`
	LogLevel        string `mapstructure:"LOG_LEVEL"`
	PortAPI         int    `mapstructure:"PORT_API"`
	PortBot         int    `mapstructure:"PORT_BOT"`
	PortWeb         int    `mapstructure:"PORT_WEB"`
	HostBot         string `mapstructure:"HOST_BOT"`
}

func Load() (*Config, error) {
	v := viper.New()
	v.SetConfigFile("/home/httpsms/.env")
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
		"HTTPSMS_API_KEY",
		"HTTPSMS_API_URL",
		"HTTPSMS_FROM",
		"PROMOTER_TELEGRAM_IDS",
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
	v.SetDefault("PROMOTER_TELEGRAM_IDS", "")
	v.SetDefault("ADMIN_TELEGRAM_IDS", "")

	if err := v.ReadInConfig(); err != nil {
		if _, err := os.Stat(".env"); err == nil {
			v.SetConfigFile(".env")
			_ = v.ReadInConfig()
		}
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

// PromoterAllowlist returns the Telegram user IDs permitted to run promoter
// commands. An empty result means nobody is allowed: promoter commands can send
// SMS to every customer, so access must be granted explicitly.
func (c *Config) PromoterAllowlist() map[int64]bool {
	allowed := make(map[int64]bool)
	for _, part := range strings.Split(c.PromoterIDs, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil {
			allowed[id] = true
		}
	}
	return allowed
}

type ErrMissingConfig struct {
	Key string
}

func (e ErrMissingConfig) Error() string {
	return "missing required config: " + e.Key
}

func GetEnvPath() string {
	if _, err := os.Stat("/home/httpsms/.env"); err == nil {
		return "/home/httpsms/.env"
	}
	return filepath.Join(".", ".env")
}
