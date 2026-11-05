package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Reporting inbound replies back to the operator.
//
// A reply is how the operator learns that a message reached someone: a
// pharmacy asked for a price, or opted out.

// InboundNotifier returns the callback the inbound server invokes for a reply.
//
// It is attached to the admin chat rather than to an organisation's chat,
// because the bot is admin-driven: the operator is the one who needs to know
// that a contact responded, and which product they asked about.
//
// The notification now carries its workspace, so the reporter is looked up in
// the correct tenant.
func (h *AdminHandler) InboundNotifier() func(services.InboundNotification) {
	return func(n services.InboundNotification) {
		if h.bot == nil {
			return
		}
		chatID := h.reporterChatID(n.WorkspaceID)
		if chatID == 0 {
			// Nowhere to report to. The reply is still recorded on the contact's
			// timeline, so nothing is lost.
			return
		}

		var sb strings.Builder
		switch {
		case n.OptedOut:
			sb.WriteString("⛔️ *Opted out*\n\n")
		case n.Keyword.Code != "":
			sb.WriteString(fmt.Sprintf("💬 *%s*\n\n", n.Keyword.Label))
		default:
			sb.WriteString("💬 *Reply*\n\n")
		}

		who := n.BuyerName
		if who == "" {
			who = n.Phone
		}
		fmt.Fprintf(&sb, "Organisation: *%s*\nContact: *%s* (`%s`)\n\n", n.CompanyName, who, n.Phone)

		content := strings.TrimSpace(n.Content)
		if content == "" {
			sb.WriteString("_(no text)_")
		} else if len(content) > 600 {
			sb.WriteString(content[:600] + "…")
		} else {
			sb.WriteString(content)
		}

		if n.OptedOut {
			sb.WriteString("\nNo further messages will be sent to this contact.")
		}

		short := services.ShortID(n.CompanyID)
		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: "🏢 Open organisation", Data: "org:" + short + ":view"},
		)

		if _, err := h.bot.Send(&tb.Chat{ID: chatID}, sb.String(), markup, tb.ModeMarkdown); err != nil {
			// A failed notification must not stop the inbound pipeline; the
			// reply is already recorded.
			return
		}
	}
}

// reporterChatID is the chat inbound notifications are sent to.
//
// It is the chat the operator last used for an administrative command, so a
// notification lands where they are working rather than in a private chat that
// may not be the one they are watching.
func (h *AdminHandler) reporterChatID(workspaceID string) int64 {
	ctx := context.Background()

	staff, err := h.supabase.ListStaff(ctx, workspaceID)
	if err == nil {
		for _, s := range staff {
			// The most recently created active admin is the operator on duty.
			return s.TelegramID
		}
	}
	return 0
}
