package fsm

import (
	"context"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The active context is what tells a bare photo upload which product it belongs
// to, so a leak between users would attach one organisation's product photo to
// another's catalogue.
func TestActiveContextIsPerUser(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	m := NewManager(store)

	_ = m.SetActiveOrg(ctx, 111, "orgaaaa111111")
	_ = m.SetActiveProduct(ctx, 111, "prodaaaa111111")

	_ = m.SetActiveOrg(ctx, 222, "orgbbbb222222")
	_ = m.SetActiveProduct(ctx, 222, "prodbbbb222222")

	if got := m.ActiveOrgShort(ctx, 111); got != "orgaaaa111111" {
		t.Errorf("user 111 org = %q, want orgaaaa111111", got)
	}
	if got := m.ActiveProductShort(ctx, 111); got != "prodaaaa111111" {
		t.Errorf("user 111 product = %q, want prodaaaa111111", got)
	}
	if got := m.ActiveProductShort(ctx, 222); got != "prodbbbb222222" {
		t.Errorf("user 222 product = %q, want prodbbbb222222", got)
	}
}

func TestActiveContextUnknownUserIsEmpty(t *testing.T) {
	m := NewManager(NewMemoryStore())
	ctx := context.Background()

	if got := m.ActiveOrgShort(ctx, 999); got != "" {
		t.Errorf("expected an empty org for an unknown user, got %q", got)
	}
	if got := m.ActiveProductShort(ctx, 999); got != "" {
		t.Errorf("expected an empty product for an unknown user, got %q", got)
	}
}

// Setting one key must not clobber the other: a product is opened without the
// organisation ever being opened first, and vice versa.
func TestActiveContextKeysAreIndependent(t *testing.T) {
	ctx := context.Background()
	m := NewManager(NewMemoryStore())

	_ = m.SetActiveProduct(ctx, 7, "productxxxxxx")
	if got := m.ActiveOrgShort(ctx, 7); got != "" {
		t.Errorf("setting the product must not set the org, got %q", got)
	}

	_ = m.SetActiveOrg(ctx, 7, "orgxxxxxxx")
	if got := m.ActiveProductShort(ctx, 7); got != "productxxxxxx" {
		t.Errorf("setting the org cleared the product, got %q", got)
	}
}

func TestMemoryActiveContextExpires(t *testing.T) {
	ctx := context.Background()
	store := &memoryStore{items: map[int64]*services.FSMState{}, active: map[int64]activeEntry{}}
	m := NewManager(store)

	_ = m.SetActiveOrg(ctx, 5, "orgaaaa111111")
	if got := m.ActiveOrgShort(ctx, 5); got != "orgaaaa111111" {
		t.Fatal("setup failed")
	}

	// The memory store has no sweeper, so expiry is enforced on read. This is
	// what stops the degraded mode leaking one entry per user forever.
	store.mu.Lock()
	entry := store.active[5]
	entry.expiresAt = time.Now().Add(-time.Minute)
	store.active[5] = entry
	store.mu.Unlock()

	if got := m.ActiveOrgShort(ctx, 5); got != "" {
		t.Errorf("an expired entry must read as empty, got %q", got)
	}
}

func TestClearActiveContext(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	m := NewManager(store)

	_ = m.SetActiveOrg(ctx, 3, "orgaaaa111111")
	_ = m.ClearActiveContext(ctx, 3)

	if got := m.ActiveOrgShort(ctx, 3); got != "" {
		t.Errorf("expected the context to be cleared, got %q", got)
	}
}
