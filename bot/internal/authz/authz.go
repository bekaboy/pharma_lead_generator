// Package authz centralises authorisation for privileged bot commands.
//
// Two actor kinds exist:
//
//	admin          — full control, identified by the staff table (seeded from
//	                  ADMIN_TELEGRAM_IDS on first boot)
//	company owner  — identified by being the Telegram chat bound to an
//	                  organisation whose status is 'active'
//
// Both checks fail closed: an unconfigured admin allowlist denies every admin
// command rather than granting access to everyone.
package authz

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Role describes what a caller is allowed to do.
type Role string

const (
	RoleNone         Role = "none"
	RoleViewer       Role = "viewer"
	RoleOperator     Role = "operator"
	RoleAdmin        Role = "admin"
	RoleCompanyOwner Role = "company_owner"
)

func (r Role) atLeast(want Role) bool {
	order := map[Role]int{
		RoleNone: 0, RoleViewer: 1, RoleCompanyOwner: 2, RoleOperator: 3, RoleAdmin: 4,
	}
	return order[r] >= order[want]
}

// Membership is one Telegram user's role inside one workspace.
type Membership struct {
	WorkspaceID string
	Role        Role
}

// Authorizer resolves a Telegram user to a role and a workspace.
type Authorizer struct {
	supabase *services.SupabaseClient
	// bootstrapAdmins are Telegram IDs allowed before the staff table is
	// populated. Empty means no admin access at all.
	bootstrapAdmins map[int64]bool
	staff           map[int64]Membership
}

func New(supabase *services.SupabaseClient, bootstrapIDs []int64) *Authorizer {
	return &Authorizer{
		supabase:        supabase,
		bootstrapAdmins: toSet(bootstrapIDs),
		staff:           map[int64]Membership{},
	}
}

func toSet(ids []int64) map[int64]bool {
	set := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id != 0 {
			set[id] = true
		}
	}
	return set
}

// Refresh reloads the staff table. Called at boot and after any staff change so
// revoking an admin takes effect without a redeploy.
//
// Each row carries its workspace, so one admin's membership can never be
// interpreted as another's.
func (a *Authorizer) Refresh(ctx context.Context) error {
	spaces, err := a.supabase.ListWorkspaces(ctx)
	if err != nil {
		// Keep the bootstrap allowlist usable if the table is unreachable, but
		// never silently grant more access than configured.
		return err
	}
	a.staff = make(map[int64]Membership)
	for _, w := range spaces {
		staff, err := a.supabase.ListStaff(ctx, w.ID)
		if err != nil {
			return err
		}
		for _, s := range staff {
			if s.Active {
				a.staff[s.TelegramID] = Membership{WorkspaceID: w.ID, Role: Role(s.Role)}
			}
		}
	}
	return nil
}

// StartAutoRefresh begins a background goroutine that refreshes the staff
// cache every 5 minutes. This picks up manual DB changes (e.g., direct SQL
// updates to staff.active) without requiring a bot restart or a handler call.
func (a *Authorizer) StartAutoRefresh(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := a.Refresh(context.Background()); err != nil {
					log.Printf("authz auto-refresh failed: %v", err)
				}
			}
		}
	}()
}

// SeedStaff ensures the bootstrap admin IDs exist in the staff table, so they
// survive even if ADMIN_TELEGRAM_IDS is later removed.
// SeedStaff activates every id in ADMIN_TELEGRAM_IDS and revokes bootstrap
// accounts that are no longer listed, so removing an id from the env var
// actually removes admin access rather than having it restored on restart.
func (a *Authorizer) SeedStaff(ctx context.Context) error {
	for id := range a.bootstrapAdmins {
		if err := a.supabase.EnsureStaff(ctx, id, "admin"); err != nil {
			return err
		}
	}
	if n, err := a.supabase.RevokeBootstrapStaff(ctx, a.bootstrapAdmins); err != nil {
		return err
	} else if n > 0 {
		log.Printf("revoked %d bootstrap admin(s) no longer in ADMIN_TELEGRAM_IDS", n)
	}
	return a.Refresh(ctx)
}

// MembershipFor resolves a Telegram user ID to its workspace and role.
//
// Staff rows are authoritative. A bootstrap id that has not been written to the
// staff table yet still resolves to the workspace it owns, so the very first
// boot cannot lock the operator out.
func (a *Authorizer) MembershipFor(ctx context.Context, telegramID int64) Membership {
	if m, ok := a.staff[telegramID]; ok {
		return m
	}
	if a.bootstrapAdmins[telegramID] && a.supabase != nil {
		// The staff row may not exist yet on a very first boot. The workspace
		// owned by this Telegram id is still the correct tenant.
		if w, err := a.supabase.GetWorkspaceByTelegramID(ctx, telegramID); err == nil && w != nil {
			return Membership{WorkspaceID: w.ID, Role: RoleAdmin}
		}
	}

	// Fail closed: if the membership lookup cannot be performed, nobody is an
	// owner. Guessing here would grant access on a transient database error.
	if a.supabase == nil {
		return Membership{}
	}
	company, err := a.supabase.GetActiveCompanyByChatID(ctx, telegramID)
	if err != nil || company == nil {
		return Membership{}
	}
	return Membership{Role: RoleCompanyOwner}
}

// RoleFor resolves a Telegram user ID to its highest role.
func (a *Authorizer) RoleFor(ctx context.Context, telegramID int64) Role {
	return a.MembershipFor(ctx, telegramID).Role
}

// WorkspaceID returns the workspace a Telegram user belongs to, or "" when the
// user is not an active member of one.
func (a *Authorizer) WorkspaceID(ctx context.Context, telegramID int64) string {
	return a.MembershipFor(ctx, telegramID).WorkspaceID
}

// Guard wraps a handler so it only runs for callers holding at least wantRole.
func (a *Authorizer) Guard(wantRole Role, denied string, next tb.HandlerFunc) tb.HandlerFunc {
	return func(c tb.Context) error {
		role := a.RoleFor(context.Background(), c.Sender().ID)
		if !role.atLeast(wantRole) {
			if denied != "" {
				return c.Send(denied)
			}
			return nil
		}
		return next(c)
	}
}

// GuardAdmin is the common case.
func (a *Authorizer) GuardAdmin(next tb.HandlerFunc) tb.HandlerFunc {
	return a.Guard(RoleAdmin, "⛔️ Admin access required.", next)
}

// IsAdmin reports whether the ID has admin rights, for use in non-command paths.
func (a *Authorizer) IsAdmin(ctx context.Context, telegramID int64) bool {
	return a.RoleFor(ctx, telegramID).atLeast(RoleAdmin)
}

// ParseIDList turns "111, 222 ,333" into int64 IDs, ignoring junk entries.
func ParseIDList(raw string) []int64 {
	var out []int64
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var id int64
		negative := false
		for i, r := range part {
			if i == 0 && r == '-' {
				negative = true
				continue
			}
			if r < '0' || r > '9' {
				id = 0
				break
			}
			id = id*10 + int64(r-'0')
		}
		if negative {
			id = -id
		}
		if id != 0 {
			out = append(out, id)
		}
	}
	return out
}
