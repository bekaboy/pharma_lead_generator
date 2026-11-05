package handlers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// /importer is the operator's index of suppliers: whether they are linked,
// how current their catalogue is, and the buttons that act on them.
func (h *AdminHandler) handleImporterCommand(c tb.Context) error {
	ctx := context.Background()
	args := args(c)
	if len(args) > 0 {
		comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), args[0])
		if err != nil {
			return c.Send("No importer with that id.")
		}
		return h.showOrgProfile(c, comp)
	}

	importers, err := h.supabase.ListImporters(ctx, h.workspaceID(c), 50)
	if err != nil {
		return c.Send("Could not load importers.")
	}
	if len(importers) == 0 {
		return c.Send("No importers yet. Register one or invite via an organisation card.")
	}

	markup := &tb.ReplyMarkup{}
	for _, imp := range importers {
		link := "unlinked"
		if imp.TelegramID != 0 {
			link = "linked"
		}
		verify := "never verified"
		if imp.LastVerified != nil {
			verify = "verified " + imp.LastVerified.UTC().Format("02 Jan")
		}
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(fmt.Sprintf("%s · %s · %s · %d products", imp.Name, link, verify, imp.ProductCount)),
			Data: "org:" + services.ShortID(imp.ID) + ":view",
		})
	}
	inlineRow(markup, homeButton())
	return c.Send("🏭 *Importers*\n\nTap one for details, products, invite and nudge.",
		markup, tb.ModeMarkdown)
}

// importerVerificationLabel is shared by screens that show freshness.
func importerVerificationLabel(last *time.Time) string {
	if last == nil {
		return "never verified"
	}
	return strings.TrimSpace(last.UTC().Format("02 Jan 2006"))
}
