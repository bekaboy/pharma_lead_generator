package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnsureAPIUser guarantees a row in the httpSMS users table whose api_key
// matches the key the bot authenticates with.
//
// The bot and the httpSMS API share one database, but nothing seeded this row:
// start_all.sh did it on the old deployment and Render does not run that script.
// With no user, every /v1/messages/send call fails x-api-key auth with 401, so
// the entire send pipeline is dead regardless of how correct the code is.
func (c *SupabaseClient) EnsureAPIUser(ctx context.Context, userID, apiKey string) error {
	if userID == "" {
		userID = "system-user-id"
	}
	if apiKey == "" {
		return fmt.Errorf("HTTPSMS_API_KEY is not set; cannot authenticate against the httpSMS API")
	}

	var existing string
	err := c.pool.QueryRow(ctx, `SELECT api_key FROM users WHERE id = $1`, userID).Scan(&existing)
	switch {
	case err == nil:
		if existing == apiKey {
			return nil // already correct
		}
		// The stored key drifted from the configured one; realign it so the
		// bot's configured key is the one that authenticates.
		if _, err := c.pool.Exec(ctx, `UPDATE users SET api_key = $2, updated_at = $3 WHERE id = $1`,
			userID, apiKey, time.Now().UTC()); err != nil {
			return fmt.Errorf("update api key: %w", err)
		}
		log.Printf("httpSMS api_key realigned for user %s", userID)
		return nil
	case isNoRows(err):
		if _, err := c.pool.Exec(ctx, `
			INSERT INTO users (id, email, api_key, timezone, created_at, updated_at)
			VALUES ($1, $2, $3, 'UTC', $4, $4)
			ON CONFLICT (id) DO UPDATE SET api_key = EXCLUDED.api_key, updated_at = EXCLUDED.updated_at
		`, userID, userID+"@httpsms.local", apiKey, time.Now().UTC()); err != nil {
			return fmt.Errorf("create api user: %w", err)
		}
		log.Printf("seeded httpSMS api user %s so sends can authenticate", userID)
		return nil
	default:
		return fmt.Errorf("look up api user: %w", err)
	}
}

// CountRegisteredPhones reports how many handsets are registered with httpSMS.
// Sending requires one: the API rejects messages when no SIM is attached.
func (c *SupabaseClient) CountRegisteredPhones(ctx context.Context) (int, error) {
	var n int
	err := c.pool.QueryRow(ctx, `SELECT COUNT(*) FROM phones`).Scan(&n)
	return n, err
}

// WarnIfCannotSend surfaces the two conditions that make every send fail, so
// they are visible in the boot log instead of only surfacing as a 401 later.
func (c *SupabaseClient) WarnIfCannotSend(ctx context.Context) {
	spaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		log.Printf("could not check workspaces: %v", err)
		return
	}

	// Readiness is per workspace: one paired handset does not make another
	// tenant's sends work, and a warning that only counted phones in total
	// would hide exactly that gap.
	ready := 0
	for _, w := range spaces {
		ok, err := c.PhoneRegistered(ctx, w.HTTPSMSUserID, w.SenderNumber)
		if err != nil {
			log.Printf("could not check the phone for workspace %q: %v", w.Name, err)
			continue
		}
		if !ok {
			log.Printf("WARNING: workspace %q has no phone registered for %s under httpSMS user %s; its sends will fail until the handset is paired",
				w.Name, w.SenderNumber, w.HTTPSMSUserID)
			continue
		}
		ready++
		log.Printf("httpSMS ready for workspace %q: %s registered", w.Name, w.SenderNumber)
	}
	if ready == 0 {
		log.Println("WARNING: no workspace has a paired phone; all sends will fail until one is added")
	}
}

// isNoRows reports whether err is pgx's empty-result sentinel.
func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
