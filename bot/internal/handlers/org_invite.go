package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Importer invites: generate a single-use t.me link, or send it by SMS to the
// organisation's registered phone.

func (h *AdminHandler) handleOrgInviteCallback(c tb.Context, data string) error {
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	ctx := context.Background()

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), parts[1])
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	action := ""
	if len(parts) > 2 {
		action = parts[2]
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}

	switch action {
	case "", "link":
		return h.showOrgInvite(c, comp)
	case "sms":
		return h.sendOrgInviteSMS(c, comp)
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func (h *AdminHandler) showOrgInvite(c tb.Context, comp *services.Company) error {
	ctx := context.Background()

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}
	if profile.OrgType != services.OrgTypeImport {
		return c.Send(fmt.Sprintf("🔗 *%s* is a wholesaler.\n\n"+
			"Telegram invites are only for importers; wholesalers link from their SMS.",
			escapeMD(profile.Name)), backToOrg(profile.ID), tb.ModeMarkdown)
	}
	if profile.TelegramChatID != 0 {
		return c.Send(fmt.Sprintf("🔗 *%s* is already connected.\n\n"+
			"The importer can use /start in this bot to see their products.",
			escapeMD(profile.Name)), backToOrg(profile.ID), tb.ModeMarkdown)
	}

	token, expires, err := h.supabase.NewOrgInvite(ctx, comp.ID, c.Sender().ID)
	if err != nil {
		return c.Send("❌ Could not create an invite. Please try again.")
	}
	link := services.OrgInviteLink(h.cfg.TelegramBotUsername, token)
	if link == "" {
		return c.Send("❌ TELEGRAM_BOT_USERNAME is not set, so a deep link cannot be built.")
	}
	log.Printf("invite: created for %s (expires %s)", services.ShortID(comp.ID), expires.UTC().Format(time.RFC3339))

	text := fmt.Sprintf("🔗 *Invite %s to Telegram*\n\n`%s`\n\n"+
		"Single use · expires %s.\nForward it to the importer, or send it by SMS.",
		escapeMD(profile.Name), link, expires.Format("2 Jan 2006"))

	markup := &tb.ReplyMarkup{}
	if strings.TrimSpace(profile.Phone) != "" {
		inlineRow(markup, tb.Btn{Text: "📨 Send by SMS", Data: "orgi:" + services.ShortID(comp.ID) + ":sms"})
	}
	inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "org:" + services.ShortID(comp.ID) + ":view"})

	return c.Send(text, markup, tb.ModeMarkdown)
}

func (h *AdminHandler) sendOrgInviteSMS(c tb.Context, comp *services.Company) error {
	ctx := context.Background()

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}
	if profile.OrgType != services.OrgTypeImport {
		return c.Send("Only importer organisations get a Telegram invite.")
	}
	if profile.TelegramChatID != 0 {
		return c.Send("This importer is already connected on Telegram.")
	}
	phone := strings.TrimSpace(profile.Phone)
	if phone == "" {
		markup := &tb.ReplyMarkup{}
		inlineRow(markup, tb.Btn{Text: "✏️ Add phone", Data: "orge:" + services.ShortID(comp.ID) + ":phone"})
		inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "orgi:" + services.ShortID(comp.ID)})
		return c.Send("This organisation has no phone number yet.", markup)
	}
	if h.httpsms == nil {
		return c.Send("❌ SMS is not configured on this deployment.")
	}

	token, _, err := h.supabase.NewOrgInvite(ctx, comp.ID, c.Sender().ID)
	if err != nil {
		return c.Send("❌ Could not create an invite. Please try again.")
	}
	link := services.OrgInviteLink(h.cfg.TelegramBotUsername, token)
	if link == "" {
		return c.Send("❌ TELEGRAM_BOT_USERNAME is not set, so a deep link cannot be built.")
	}

	ws := h.workspaceID(c)
	httpsms, err := h.httpsmsForWorkspace(context.Background(), ws)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ Cannot send: %v", err))
	}

	body := fmt.Sprintf("%s invited you to manage their products on Telegram: %s", comp.Name, link)
	requestID := fmt.Sprintf("orginvite-%s-%d", services.ShortID(comp.ID), time.Now().Unix())
	if _, err := httpsms.SendSMS(context.Background(), phone, body, requestID); err != nil {
		return c.Send(fmt.Sprintf("❌ SMS to %s failed: %v", phone, err))
	}
	log.Printf("invite: SMS sent for %s to %s", services.ShortID(comp.ID), phone)

	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "org:" + services.ShortID(comp.ID) + ":view"})
	return c.Send(fmt.Sprintf("✅ Invite sent by SMS to %s.", phone), markup)
}

func backToOrg(companyID string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "↩ Back", Data: "org:" + services.ShortID(companyID) + ":view"})
	return m
}
