package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The wholesaler's own buttons must stay reachable by a non-operator. The buyer
// is resolved from the chat id inside the handler, so no payload needs to carry
// an identity and there is nothing for a forwarding attacker to gain.
func TestBuyerCallbacksStayOpen(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}, buyers: &BuyerHandler{}}

	for _, data := range []string{
		"b:menu", "b:offers", "b:details", "b:settings", "b:stop", "b:stop:yes", "b:resume",
		"b:tg:on", "b:tg:off", "b:sms:on", "b:sms:off",
	} {
		route, ok := h.routeFor(data)
		if !ok {
			t.Errorf("%q: expected a route", data)
			continue
		}
		if route.admin {
			t.Errorf("%q: wholesaler payload must not be admin-gated", data)
		}
	}
}

func TestBuyerCallbacksWithoutHandlerHaveNoRoute(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}
	if _, ok := h.routeFor("b:menu"); ok {
		t.Error("a b: payload must not route before the buyer handler is attached")
	}
}

// The channel composer is operator-only. Every payload it constructs goes
// through the single callback handler, so each one has to be gated here even
// though the /channel command is behind GuardAdmin.
func TestChannelCallbacksRequireAdmin(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}

	const id = "123e4567-e89b-12d3-a456-426614174000"
	for _, data := range []string{
		"chn:manage", "chn:refresh", "chn:new", "chn:tgts", "chn:next",
		"chn:all", "chn:none", "chn:list", "chn:hist", "chn:hp:10",
		"chn:cancel", "chn:done", "chn:back", "chn:post",
		"chn:a:-1001234567890", "chn:g:-1001234567890",
		"chn:i:" + id, "chn:t:" + id,
	} {
		route, ok := h.routeFor(data)
		if !ok {
			t.Errorf("%q: expected a route", data)
			continue
		}
		if !route.admin {
			t.Errorf("%q: channel payload must be admin-gated", data)
		}
	}
}

func TestChannelPayloadsFitTelegramLimit(t *testing.T) {
	const id = "123e4567-e89b-12d3-a456-426614174000"
	for _, data := range []string{
		"chn:manage", "chn:refresh", "chn:new", "chn:tgts", "chn:next",
		"chn:all", "chn:none", "chn:list", "chn:hist", "chn:hp:10",
		"chn:cancel", "chn:done", "chn:back", "chn:post",
		"chn:a:-1001234567890", "chn:g:-1001234567890",
		"chn:i:" + id, "chn:t:" + id,
	} {
		if len(data) > 64 {
			t.Errorf("callback payload %q is %d bytes, Telegram allows 64", data, len(data))
		}
	}
}

func TestRenderChannelBodyListsPricesAndSupplier(t *testing.T) {
	body := renderChannelBody([]services.Offer{
		{Name: "Paracetamol 500mg", CompanyName: "Adulis Pharma", Price: 12.5, UnitsPerBox: 20},
		{Name: "Amoxicillin 250mg", CompanyName: "Adulis Pharma", BulkPrice: 100},
	})

	for _, want := range []string{"Adulis Pharma", "Paracetamol 500mg", "12.50 ETB", "20/box", "Amoxicillin 250mg", "bulk 100.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("channel body is missing %q:\n%s", want, body)
		}
	}
}

func TestChannelSelectedIgnoresEmptySegments(t *testing.T) {
	got := channelSelected("a,,b, ,c")
	if len(got) != 3 || !got["a"] || !got["b"] || !got["c"] {
		t.Fatalf("channelSelected = %v", got)
	}
}

func TestChannelBotCanPost(t *testing.T) {
	cases := []struct {
		chatType string
		role     tb.MemberStatus
		want     bool
	}{
		{services.ChannelChatChannel, tb.Administrator, true},
		{services.ChannelChatChannel, tb.Creator, true},
		{services.ChannelChatChannel, tb.Member, false},
		{services.ChannelChatGroup, tb.Member, true},
		{services.ChannelChatSuperGroup, tb.Administrator, true},
		{services.ChannelChatGroup, tb.Left, false},
		{services.ChannelChatGroup, tb.Kicked, false},
		{services.ChannelChatGroup, tb.Restricted, false},
	}
	for _, tc := range cases {
		if got := channelBotCanPost(tc.chatType, tc.role); got != tc.want {
			t.Errorf("channelBotCanPost(%q, %q) = %v, want %v", tc.chatType, tc.role, got, tc.want)
		}
	}
}

func TestChannelRegistrationRequiresAdminAndPostingRights(t *testing.T) {
	cases := []struct {
		chatType string
		role     tb.MemberStatus
		admin    bool
		register bool
		pause    bool
	}{
		{services.ChannelChatChannel, tb.Administrator, true, true, false},
		{services.ChannelChatGroup, tb.Member, true, true, false},
		{services.ChannelChatGroup, tb.Member, false, false, false},
		{services.ChannelChatChannel, tb.Member, true, false, true},
		{services.ChannelChatGroup, tb.Left, false, false, true},
		{"private", tb.Member, true, false, false},
	}
	for _, tc := range cases {
		register, pause := channelRegistrationDecision(tc.chatType, tc.role, tc.admin)
		if register != tc.register || pause != tc.pause {
			t.Errorf("channelRegistrationDecision(%q, %q, %v) = (%v, %v), want (%v, %v)",
				tc.chatType, tc.role, tc.admin, register, pause, tc.register, tc.pause)
		}
	}
}

func TestChannelTargetLineShowsTypeUsernameAndPausedState(t *testing.T) {
	line := channelTargetLine(services.ChannelTarget{
		ChatID: -1001234567890, Title: "Adulis Sales", ChatType: services.ChannelChatGroup,
		Username: "@adulis_sales", Active: false,
	})
	for _, want := range []string{"👥", "Adulis Sales", "adulis", "Group", "paused"} {
		if !strings.Contains(line, want) {
			t.Errorf("target line missing %q: %s", want, line)
		}
	}
}

func TestChannelPostSnippetUsesFirstLineAndStaysShort(t *testing.T) {
	if got := channelPostSnippet("\n\nFirst line\nSecond line"); got != "First line" {
		t.Fatalf("snippet = %q", got)
	}
	long := strings.Repeat("x", 200)
	if got := channelPostSnippet(long); len(got) > 64 {
		t.Fatalf("snippet is %d bytes, want a short label", len(got))
	}
}
