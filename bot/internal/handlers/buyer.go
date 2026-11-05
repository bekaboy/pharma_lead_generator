package handlers

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// BuyerHandler is the wholesaler-facing side of the bot.
//
// A wholesaler is not a company owner: they are a buyer record whose Telegram
// chat was linked by the invite in an SMS. Every action here resolves the buyer
// from the chat id Telegram supplies, never from the callback payload, so one
// contact can never act on another's record.
type BuyerHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
}

func NewBuyerHandler(bot *tb.Bot, supabase *services.SupabaseClient) *BuyerHandler {
	return &BuyerHandler{bot: bot, supabase: supabase}
}

func (h *BuyerHandler) RegisterRoutes() {
	h.bot.Handle("/stop", h.handleStopCommand)
	h.bot.Handle("/resume", h.handleResumeCommand)
	h.bot.Handle("/offers", h.handleOffersCommand)
}

// resolve loads the buyer behind the sender's chat.
func (h *BuyerHandler) resolve(c tb.Context) (*services.Buyer, error) {
	return h.supabase.FindBuyerByChatID(context.Background(), c.Sender().ID)
}

// require resolves the buyer, answering with a clear message when the chat is
// not linked. Callers only need a nil check.
func (h *BuyerHandler) require(c tb.Context) *services.Buyer {
	buyer, err := h.resolve(c)
	if err != nil {
		_ = c.Send("Could not look up your details. Please try again shortly.")
		return nil
	}
	if buyer == nil {
		_ = c.Send("This account is not linked to a supplier yet.\n\n" +
			"Ask your supplier for an invite link, or open the link they sent you by SMS.")
		return nil
	}
	return buyer
}

// RenderMenu is the wholesaler home screen. CompanyHandler calls it from /start
// when the sender is a linked buyer rather than an organisation owner.
func (h *BuyerHandler) RenderMenu(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}

	name := strings.TrimSpace(buyer.Name)
	if name == "" {
		name = strings.TrimSpace(buyer.CompanyName)
	}
	greeting := "Welcome back 👋"
	if name != "" {
		greeting = "Welcome back, " + escapeMD(name) + " 👋"
	}

	return c.Send(greeting+"\n\n"+
		"Special offers from your suppliers arrive here and by SMS.\n"+
		"Use the buttons below, or send /stop at any time.",
		buyerMenu(), tb.ModeMarkdown)
}

func buyerMenu() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "🛍 Latest offers", Data: "b:offers"})
	inlineRow(m,
		tb.Btn{Text: "🏢 My details", Data: "b:details"},
		tb.Btn{Text: "⚙️ Settings", Data: "b:settings"},
	)
	inlineRow(m, tb.Btn{Text: "🛑 Stop messages", Data: "b:stop"})
	return m
}

func (h *BuyerHandler) handleOffersCommand(c tb.Context) error {
	return h.renderOffers(c)
}

func (h *BuyerHandler) renderOffers(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}

	ws, err := h.supabase.WorkspaceForCompanyID(context.Background(), buyer.CompanyID)
	if err != nil {
		return c.Send("Could not load offers right now. Please try again later.")
	}
	offers, err := h.supabase.ListOffers(context.Background(), ws, 10)
	if err != nil {
		return c.Send("Could not load offers right now. Please try again later.")
	}
	if len(offers) == 0 {
		return c.Send("No offers are running right now. You will be notified when a supplier publishes one.", buyerMenu())
	}

	var sb strings.Builder
	sb.WriteString("🛍 *Latest offers*\n\n")
	for _, o := range offers {
		fmt.Fprintf(&sb, "• *%s*", escapeMD(o.Name))
		if o.Price > 0 {
			fmt.Fprintf(&sb, " — %.2f ETB", o.Price)
		}
		if o.BulkPrice > 0 {
			fmt.Fprintf(&sb, " (bulk %.2f)", o.BulkPrice)
		}
		if o.CompanyName != "" {
			fmt.Fprintf(&sb, "\n   %s", escapeMD(o.CompanyName))
		}
		if o.UnitsPerBox > 0 {
			fmt.Fprintf(&sb, " · %d/box", o.UnitsPerBox)
		}
		sb.WriteString("\n")
	}
	sb.WriteString("\nContact the supplier to order.")
	return c.Send(sb.String(), buyerMenu(), tb.ModeMarkdown)
}

func (h *BuyerHandler) renderDetails(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}

	var sb strings.Builder
	sb.WriteString("🏢 *My details*\n\n")
	line := func(label, value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			fmt.Fprintf(&sb, "%s: %s\n", label, escapeMD(value))
		}
	}
	line("Name", buyer.Name)
	line("Company", buyer.CompanyName)
	line("Phone", buyer.Phone)
	line("Region", buyer.Region)
	line("Tier", buyer.Tier)
	sb.WriteString("\nAsk your supplier to change these details.")

	return c.Send(sb.String(), buyerMenu(), tb.ModeMarkdown)
}

// handleStopCommand is the explicit /stop command: it acts immediately, because
// typing the command is already an unambiguous request.
func (h *BuyerHandler) handleStopCommand(c tb.Context) error {
	return h.stop(c)
}

// confirmStop is the inline-button path, which asks first: a button is one tap
// away from being pressed by accident.
func (h *BuyerHandler) renderSettings(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}

	onOff := func(on bool) string {
		if on {
			return "on"
		}
		return "off"
	}

	m := &tb.ReplyMarkup{}
	if buyer.TelegramOptIn {
		inlineRow(m, tb.Btn{Text: "🔕 Pause Telegram", Data: "b:tg:off"})
	} else {
		inlineRow(m, tb.Btn{Text: "🔔 Resume Telegram", Data: "b:tg:on"})
	}
	if buyer.OptIn {
		inlineRow(m, tb.Btn{Text: "🔕 Pause SMS", Data: "b:sms:off"})
	} else {
		inlineRow(m, tb.Btn{Text: "🔔 Resume SMS", Data: "b:sms:on"})
	}
	inlineRow(m, tb.Btn{Text: "↩ Back", Data: "b:menu"})

	return c.Send(fmt.Sprintf("⚙️ *Settings*\n\nTelegram: %s\nSMS: %s",
		onOff(buyer.TelegramOptIn), onOff(buyer.OptIn)), m, tb.ModeMarkdown)
}

// setTelegramConsent changes one channel only. A contact pausing Telegram keeps
// receiving SMS, and the inverse, because the two consents are independent.
func (h *BuyerHandler) setTelegramConsent(c tb.Context, optIn bool) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}
	if err := h.supabase.SetBuyerTelegramOptIn(context.Background(), buyer.CompanyID, buyer.Phone, optIn); err != nil {
		return c.Send("Could not update your settings. Please try again.")
	}
	buyer.TelegramOptIn = optIn
	return h.renderSettingsAfterChange(c, buyer, optIn, true)
}

func (h *BuyerHandler) setSMSConsent(c tb.Context, optIn bool) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}
	if err := h.supabase.SetBuyerOptIn(context.Background(), buyer.CompanyID, buyer.Phone, optIn); err != nil {
		return c.Send("Could not update your settings. Please try again.")
	}
	log.Printf("opt-in: %s set to %t", buyer.Phone, optIn)
	buyer.OptIn = optIn
	return h.renderSettingsAfterChange(c, buyer, optIn, false)
}

func (h *BuyerHandler) renderSettingsAfterChange(c tb.Context, buyer *services.Buyer, optIn, telegram bool) error {
	state := "paused"
	if optIn {
		state = "resumed"
	}
	channel := "SMS"
	if telegram {
		channel = "Telegram"
	}
	if err := c.Send(fmt.Sprintf("✅ %s messages %s.", channel, state)); err != nil {
		return err
	}
	return h.renderSettings(c)
}

func (h *BuyerHandler) confirmStop(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "Yes, stop messages", Data: "b:stop:yes"},
		tb.Btn{Text: "Cancel", Data: "b:menu"},
	)
	return c.Send("Stop all messages?\n\n"+
		"You will not receive offers by SMS or Telegram until you send /resume.", m)
}

func (h *BuyerHandler) stop(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}
	ctx := context.Background()

	err := h.supabase.SetBuyerOptIn(ctx, buyer.CompanyID, buyer.Phone, false)
	if err != nil && err != services.ErrNotFound {
		return c.Send("Could not record your request. Please try again.")
	}
	if err := h.supabase.SetBuyerTelegramOptIn(ctx, buyer.CompanyID, buyer.Phone, false); err != nil && err != services.ErrNotFound {
		return c.Send("Could not record your request. Please try again.")
	}

	_, _ = h.supabase.RecordCustomerEvent(ctx, services.CustomerEvent{
		CompanyID: buyer.CompanyID,
		BuyerID:   &buyer.ID,
		Phone:     buyer.Phone,
		EventType: services.EventConsentWithdrawn,
		Body:      "stopped from Telegram",
	})

	return c.Send("🛑 You are unsubscribed.\n\nSend /resume whenever you want offers again.")
}

func (h *BuyerHandler) handleResumeCommand(c tb.Context) error {
	return h.resume(c)
}

func (h *BuyerHandler) resume(c tb.Context) error {
	buyer := h.require(c)
	if buyer == nil {
		return nil
	}
	ctx := context.Background()

	if err := h.supabase.SetBuyerOptIn(ctx, buyer.CompanyID, buyer.Phone, true); err != nil && err != services.ErrNotFound {
		return c.Send("Could not update your details. Please try again.")
	}
	if err := h.supabase.SetBuyerTelegramOptIn(ctx, buyer.CompanyID, buyer.Phone, true); err != nil && err != services.ErrNotFound {
		return c.Send("Could not update your details. Please try again.")
	}
	_, _ = h.supabase.RecordCustomerEvent(ctx, services.CustomerEvent{
		CompanyID: buyer.CompanyID,
		BuyerID:   &buyer.ID,
		Phone:     buyer.Phone,
		EventType: services.EventNote,
		Body:      "resumed messages from Telegram",
	})

	return c.Send("✅ You are subscribed again.\n\nYou will receive offers here and by SMS.", buyerMenu())
}

// HandleCallback routes the b: namespace. Every action re-resolves the buyer
// from the chat id, so a forwarded or guessed payload cannot read another
// contact's details.
func (h *BuyerHandler) HandleCallback(c tb.Context, data string) error {
	switch data {
	case "b:menu":
		return h.RenderMenu(c)
	case "b:offers":
		return h.renderOffers(c)
	case "b:details":
		return h.renderDetails(c)
	case "b:settings":
		return h.renderSettings(c)
	case "b:tg:on":
		return h.setTelegramConsent(c, true)
	case "b:tg:off":
		return h.setTelegramConsent(c, false)
	case "b:sms:on":
		return h.setSMSConsent(c, true)
	case "b:sms:off":
		return h.setSMSConsent(c, false)
	case "b:stop":
		return h.confirmStop(c)
	case "b:stop:yes":
		return h.stop(c)
	case "b:resume":
		return h.resume(c)
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}
