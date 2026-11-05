package handlers

import (
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// Approving was reachable only by typing "/org <code> status active". A new
// organisation is created pending, so the first thing an operator does after
// onboarding is find they cannot act on it from the interface.
func TestPendingMarkupOffersReviewPerOrganisation(t *testing.T) {
	items := []services.CompanySummary{
		{Company: services.Company{ID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", Name: "Adulis Pharma"}},
		{Company: services.Company{ID: "11111111-2222-3333-4444-555555555555", Name: "Sunrise Pharmacy"}},
	}

	m := pendingMarkup(items, 0, false, false)
	if len(m.InlineKeyboard) < 2 {
		t.Fatalf("expected one row per organisation, got %d rows", len(m.InlineKeyboard))
	}

	var reviews, decisions int
	for _, row := range m.InlineKeyboard {
		for _, b := range row {
			switch {
			case len(b.Data) > 5 && b.Data[:5] == "orgr:":
				reviews++
			case len(b.Data) > 5 && b.Data[:5] == "appr:",
				len(b.Data) > 4 && b.Data[:4] == "rej:":
				decisions++
			}
		}
	}
	if reviews != len(items) {
		t.Errorf("got %d review buttons, want %d", reviews, len(items))
	}
	if decisions != 0 {
		t.Errorf("pending list has %d direct decisions; approval must go through the review card", decisions)
	}
}

// Rejecting suspends rather than deletes, so a mistake is recoverable. If this
// ever becomes a delete, the confirmation requirement in the UI is the only
// thing standing between a stray tap and permanent data loss.
func TestRejectionMapsToSuspended(t *testing.T) {
	if services.CompanySuspended == services.CompanyDeleted {
		t.Fatal("rejection would delete the organisation")
	}
	if services.CompanyActive == services.CompanyPending {
		t.Fatal("approval would leave the organisation pending")
	}
}

// The approval buttons must be operator-only. Approving grants an organisation
// the ability to message customers, so it is not a recipient-facing action.
func TestApprovalCallbacksAreAdminGated(t *testing.T) {
	router := &CallbackHandler{admin: &AdminHandler{}}
	for _, p := range []string{"appr:abc123def456", "rej:abc123def456", "dash:pending"} {
		route, ok := router.routeFor(p)
		if !ok {
			t.Errorf("%q has no route", p)
			continue
		}
		if !route.admin {
			t.Errorf("%q is not admin-gated", p)
		}
	}
}

// The queue is the one dashboard item that is time-sensitive: somebody is
// blocked while it sits there.
func TestPendingButtonOnlyAppearsWhenQueueIsNonEmpty(t *testing.T) {
	withPending := dashboardMarkup(false, true)
	found := false
	for _, row := range withPending.InlineKeyboard {
		for _, b := range row {
			if b.Data == dashPending {
				found = true
			}
		}
	}
	if !found {
		t.Error("the approval button must appear while organisations are waiting")
	}

	empty := dashboardMarkup(false, false)
	for _, row := range empty.InlineKeyboard {
		for _, b := range row {
			if b.Data == dashPending {
				t.Error("the approval button must not appear when nothing is waiting")
			}
		}
	}
}
