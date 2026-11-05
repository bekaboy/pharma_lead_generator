package handlers

import (
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// The admin commands all sit behind GuardAdmin, but telebot keys handlers by
// event name, so every inline button lands on one tb.OnCallback handler. These
// tests pin the authorization matrix for that handler: a regression here means
// any Telegram user who can see or guess a payload can browse the operator's
// organisations, products and staged imports.
func TestAdminCallbacksRequireAdmin(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}

	adminOnly := []string{
		"orgs:2",
		"org:abc123",
		"imp:12",
		cbProductList + ":0",
		cbProductItem + ":p1",
		"proddup:7",
		"prodskip:1",
		"prodreview:save",
		"prodreview:cancel",
		"prodreview:edit:identity",
		"ptype:medicine:0",
		"prodimg:skip",
		"orgskip:1",
		"admcancel",
		"pend:12",
		"rep:abc123",
		"dash:report",
		"dash:leads",
		"dash:contacts",
		"cc:menu", "cc:list", "cc:k", "cc:append", "cc:cancel",
		"cc:s:0", "cc:f:abc:0", "cc:x:abc",
		"dash:newproduct",
		"dash:productsearch",
		"dash:lic:view",
		"dash:lic:missing",
		"np:0",
		"npo:abc123def456",
		"orgs:licv:0",
		"orgs:licm:0",
		"org:abc123def456:licup",
		"prodcancel:abc123def456",
		"praw:save",
		"praw:cancel",
		"praw:again",
		"praw:abc123def456:edit",
		"orgp:abc123def456:view:0",
		"orgp:abc123def456:paste",
		"ps:0",
		"rep:orgs:0", "rep:r:abc123def456",
		"rep:o:abc123def456", "rep:csv:abc123def456", "rep:prod:abc123def456",
		"rep:o:abc123def456:7", "rep:csv:abc123def456:7",
		"staff:list", "staff:view:1", "staff:role:1",
		"staff:setrole:1:admin", "staff:remove:1", "staff:rm:1",
	}
	for _, data := range adminOnly {
		route, ok := h.routeFor(data)
		if !ok {
			t.Errorf("%q: expected a route", data)
			continue
		}
		if !route.admin {
			t.Errorf("%q: operator payload must be admin-gated", data)
		}
	}
}

// The recipient's own lead button must stay reachable: they are the one user
// who is definitionally not an operator. Gating it would make the lead buttons
// dead on arrival, which is worse than the risk it appears to close.
func TestRecipientCallbacksStayOpen(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}

	for _, data := range []string{
		services.CallbackLead + ":p1",
		"own:list:0",
		"own:new",
		"cancel",
	} {
		route, ok := h.routeFor(data)
		if !ok {
			t.Errorf("%q: expected a route", data)
			continue
		}
		if route.admin {
			t.Errorf("%q: recipient-facing payload must not be admin-gated", data)
		}
	}
}

func TestUnknownCallbackHasNoRoute(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}

	for _, data := range []string{"", "nonsense", "orgs", "med_done_extra"} {
		if _, ok := h.routeFor(data); ok {
			t.Errorf("%q: expected no route", data)
		}
	}
}
