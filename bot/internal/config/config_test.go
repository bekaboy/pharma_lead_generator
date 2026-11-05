package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// resolveEnvFile was previously a hardcoded "/home/httpsms/.env", which meant
// running the binary from a repo checkout or a differently-laid-out container
// loaded no file at all and failed later with a misleading
// "missing required config" message.
func TestResolveEnvFilePrefersExistingCandidate(t *testing.T) {
	dir := t.TempDir()
	workdir := filepath.Join(dir, ".env")
	if err := os.WriteFile(workdir, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Chdir(dir)
	t.Setenv("ENV_FILE", "")

	if got := resolveEnvFile(); got != ".env" {
		t.Fatalf("expected the local .env, got %q", got)
	}
}

func TestResolveEnvFileHonoursEnvFileOverride(t *testing.T) {
	dir := t.TempDir()
	override := filepath.Join(dir, "production.env")
	if err := os.WriteFile(override, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The override must win even though a .env also exists in the workdir,
	// which is the case that matters: a systemd unit pointing at a specific
	// file must not be silently overridden by a stray .env.
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENV_FILE", override)

	if got := resolveEnvFile(); got != override {
		t.Fatalf("expected the ENV_FILE override %q, got %q", override, got)
	}
}

// When nothing usable exists the function must report "no file" rather than
// returning a path that is a directory or does not exist. Load then skips
// SetConfigFile and the required-key check produces the actionable
// "missing required config: DATABASE_URL" message.
func TestResolveEnvFileFallsBackWhenNothingExists(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ENV_FILE", "")

	if got := resolveEnvFile(); got != "" {
		t.Fatalf("expected no path, got %q", got)
	}
}

func TestResolveEnvFileIgnoresDirectories(t *testing.T) {
	dir := t.TempDir()
	// A directory named .env must not be selected: Viper would fail with a
	// confusing "is a directory" parse error instead of a missing-config error.
	if err := os.Mkdir(filepath.Join(dir, ".env"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(dir)
	t.Setenv("ENV_FILE", "")

	if got := resolveEnvFile(); got != "" {
		t.Fatalf("selected a directory (%q) instead of reporting no file", got)
	}
}

// Load must fail with a named key rather than a Viper parse error when no .env
// is present and the value is only available from nowhere.
func TestLoadReportsMissingKeyWithoutEnvFile(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ENV_FILE", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("REDIS_URL", "")
	t.Setenv("TELEGRAM_BOT_TOKEN", "")

	_, err := Load()
	if err == nil {
		t.Fatal("expected an error when required config is absent")
	}
	var missing ErrMissingConfig
	if !asMissingConfig(err, &missing) {
		t.Fatalf("expected ErrMissingConfig, got %T: %v", err, err)
	}
}

func asMissingConfig(err error, target *ErrMissingConfig) bool {
	m, ok := err.(ErrMissingConfig)
	if ok {
		*target = m
	}
	return ok
}

// Every field must be registered in Load's key list: viper only resolves
// environment variables for keys it knows about, so an unregistered field stays
// empty however clearly the platform sets it. A webhook secret that never
// reached the config would look configured and authenticate nothing.
func TestLoadReadsTelegramWebhookSecret(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ENV_FILE", "")
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("TELEGRAM_BOT_TOKEN", "123456:abc")
	t.Setenv("TELEGRAM_WEBHOOK_SECRET", "a-webhook-secret-value")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.TelegramWebhookSecret != "a-webhook-secret-value" {
		t.Fatalf("TELEGRAM_WEBHOOK_SECRET did not reach the config, got %q",
			cfg.TelegramWebhookSecret)
	}
}

// The secret is optional so the binary can be deployed before the variable
// exists; it must not be added to the required set.
func TestWebhookSecretIsNotRequired(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ENV_FILE", "")
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("TELEGRAM_BOT_TOKEN", "123456:abc")
	t.Setenv("TELEGRAM_WEBHOOK_SECRET", "")

	if _, err := Load(); err != nil {
		t.Fatalf("an unset webhook secret must not be fatal: %v", err)
	}
}

// Zero means "use the default", negative means "never invite". A bare
// multiplication would turn the zero value into no cooldown at all and invite
// the same contact on every send.
func TestInviteCooldownDefaultsAndDisable(t *testing.T) {
	cases := []struct {
		days int
		want time.Duration
	}{
		{0, 30 * 24 * time.Hour},
		{7, 7 * 24 * time.Hour},
		{-1, 0},
	}
	for _, tc := range cases {
		c := &Config{TelegramInviteCooldownDays: tc.days}
		if got := c.InviteCooldown(); got != tc.want {
			t.Errorf("InviteCooldown(%d) = %v, want %v", tc.days, got, tc.want)
		}
	}
}

func TestContactsAPIKeyPrefersDedicatedKey(t *testing.T) {
	cfg := Config{HTTPSMSAPIKey: "send-key", BulkCSVAPIKey: "contacts-key"}
	if got := cfg.ContactsAPIKey(); got != "contacts-key" {
		t.Errorf("ContactsAPIKey() = %q, want contacts-key", got)
	}

	cfg.BulkCSVAPIKey = "  "
	if got := cfg.ContactsAPIKey(); got != "send-key" {
		t.Errorf("ContactsAPIKey() fallback = %q, want send-key", got)
	}
}

func TestLoadReadsBulkCSVAPIKey(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ENV_FILE", "")
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("REDIS_URL", "redis://localhost:6379/0")
	t.Setenv("TELEGRAM_BOT_TOKEN", "123456:abc")
	t.Setenv("HTTPSMS_API_KEY", "send-key")
	t.Setenv("BULK_CSV_API_KEY", "contacts-key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BulkCSVAPIKey != "contacts-key" {
		t.Errorf("BulkCSVAPIKey = %q", cfg.BulkCSVAPIKey)
	}
	if got := cfg.ContactsAPIKey(); got != "contacts-key" {
		t.Errorf("ContactsAPIKey() = %q", got)
	}
}
