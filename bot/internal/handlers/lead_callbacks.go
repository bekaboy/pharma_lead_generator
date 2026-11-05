package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Reactions to direct-message buttons.
//
// A button on a promotional message is a signal: a pharmacy that taps "Request
// quote" is telling the operator it wants to buy, which is the most valuable
// signal a message can produce. Every tap is written to the contact's timeline
// and reported.

// handleLeadCallback records a button tap and answers it.
func (h *AdminHandler) handleLeadCallback(c tb.Context, data string) error {
	phone, action, ok := services.ParseLeadCallback(data)
	if !ok {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	eventType, label, ok := services.LeadEventType(action)
	if !ok {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}

	ctx := context.Background()
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return c.Respond(&tb.CallbackResponse{Text: "No workspace", ShowAlert: true})
	}

	// The contact is identified by phone number, which the button carries.
	company, err := h.supabase.FindCompanyForContact(ctx, ws, phone)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}
	if company == nil {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown contact", ShowAlert: true})
	}

	buyer, err := h.supabase.FindBuyerByPhone(ctx, company.ID, phone)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	var buyerID *string
	if buyer != nil {
		buyerID = &buyer.ID
	}

	// "Not interested" is a consent withdrawal, not a note. Recording it as a
	// note would leave the contact opted in, which is the opposite of what the
	// tap meant.
	if action == services.LeadNotInterested {
		if err := h.supabase.SetBuyerOptIn(ctx, company.ID, phone, false); err != nil && err != services.ErrNotFound {
			return c.Respond(&tb.CallbackResponse{Text: "Could not record", ShowAlert: true})
		}
	}

	if _, err := h.supabase.RecordCustomerEvent(ctx, services.CustomerEvent{
		CompanyID: company.ID,
		BuyerID:   buyerID,
		Phone:     phone,
		EventType: eventType,
		Body:      "tapped: " + action,
	}); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Could not record", ShowAlert: true})
	}

	// The contact's own message is confirmed immediately: a button that
	// visibly does nothing reads as broken, and a contact who tapped and got
	// nothing may assume they have signed up for something.
	reply := "Thank you — we will be in touch."
	switch action {
	case services.LeadQuote:
		reply = "Thank you. We will send you a quote shortly."
	case services.LeadNotInterested:
		reply = "Understood — you will not hear from us again."
	case services.LeadCallbackReq:
		reply = "Thank you. We will call you shortly."
	}
	// The contact is confirmed immediately. A button that visibly does
	// nothing reads as broken, and a contact who tapped and got nothing may
	// assume they have signed up for something. The tap is already recorded,
	// so a failure here is not worth failing the callback over.
	if h.bot != nil {
		_, _ = h.bot.Send(&tb.Chat{ID: c.Sender().ID}, reply)
	}

	// A tap is a lead, so the operator is told about it.
	who := phone
	if buyer != nil && buyer.Name != "" {
		who = fmt.Sprintf("%s (%s)", buyer.Name, phone)
	}
	go h.reportLead(ws, company.Name, who, label, phone)

	return c.Respond(&tb.CallbackResponse{Text: label, ShowAlert: false})
}

// reportLead notifies the operator that a contact acted on a direct message.
func (h *AdminHandler) reportLead(workspaceID, companyName, who, label, phone string) {
	chatID := h.reporterChatID(workspaceID)
	if chatID == 0 || h.bot == nil {
		return
	}

	// The organisation is named rather than linked: a button would need the
	// company's short id, and the operator is told which one to look for.
	msg := fmt.Sprintf("🔔 *Lead from a direct message*\n\nOrganisation: *%s*\nContact: *%s*\nThey %s.",
		companyName, who, label)

	_, _ = h.bot.Send(&tb.Chat{ID: chatID}, msg, tb.ModeMarkdown)
}

// handleSelfLink links a contact's own Telegram account to their record.
//
// A contact who messages the bot directly is far more willing to be messaged on
// Telegram than one who has only agreed to SMS, so the self-link also records
// Telegram consent. It is stored against the phone from the link parameter, and
// the caller can only ever set their own -- the chat id comes from Telegram, not
// from the payload.
func (h *AdminHandler) handleSelfLink(c tb.Context) error {
	ctx := context.Background()

	payload := strings.TrimSpace(c.Message().Payload)
	phone, ok := services.ParseSelfLink(payload)
	if !ok {
		return c.Send("Send the link you were given to connect Telegram to your record.")
	}

	// The company lookup needs a workspace. Since we don't have an admin here,
	// we look up the contact across all workspaces - the phone number uniquely
	// identifies the buyer, and the company row carries its workspace_id.
	company, err := h.supabase.FindCompanyForContactAnyWorkspace(ctx, phone)
	if err != nil {
		return c.Send("Something went wrong. Please try again.")
	}
	if company == nil {
		return c.Send("That link is not recognised. Please ask your supplier for a new one.")
	}

	username := ""
	if c.Sender().Username != "" {
		username = c.Sender().Username
	}

	if err := h.supabase.LinkBuyerTelegram(ctx, company.ID, phone,
		c.Sender().ID, c.Sender().FirstName, username); err != nil {
		return c.Send("Could not save your details. Please try again.")
	}

	if _, err := h.supabase.RecordCustomerEvent(ctx, services.CustomerEvent{
		CompanyID: company.ID,
		Phone:     phone,
		EventType: services.EventNote,
		Body:      "linked Telegram account",
	}); err != nil {
		// The link itself succeeded, so this is not worth failing on.
		_ = err
	}

	if h.buyers != nil {
		return h.buyers.RenderMenu(c)
	}

	return c.Send(
		"✅ You are connected.\n\n"+
			"You will get special offers and availability updates here as well as by SMS. "+
			"Send /stop at any time and you will not hear from us again.",
		keyboards.RemoveKeyboard(),
	)
}
