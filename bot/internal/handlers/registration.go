package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// registrationHandler implements owner self-registration: a company owner signs
// themselves up, the organisation is created in the pending state with them
// bound as owner, and an admin approves before any access is granted.
type registrationHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
}

func NewRegistrationHandler(bot *tb.Bot, supabase *services.SupabaseClient, fsm *fsm.Manager) *registrationHandler {
	return &registrationHandler{bot: bot, supabase: supabase, fsm: fsm}
}

// RegisterRoutes only claims /register. Free text is routed by TextRouter,
// which is the sole owner of tb.OnText, so registering it here would conflict.
func (h *registrationHandler) RegisterRoutes() {
	h.bot.Handle("/register", h.handleRegisterStart)
}

func (h *registrationHandler) handleRegisterStart(c tb.Context) error {
	ctx := context.Background()

	// Already bound to an organisation? Point them at their status instead of
	// silently creating a second one.
	company, status, err := h.supabase.GetCompanyForChat(ctx, c.Sender().ID)
	if err != nil {
		return c.Send("Could not look up your organisation. Try again shortly.")
	}
	if company != nil {
		switch status {
		case services.CompanyActive:
			return c.Send(fmt.Sprintf(
				"✅ You are already registered with *%s*.\n\nUse /products to manage your catalogue.",
				company.Name), keyboards.MainMenu(true), tb.ModeMarkdown)
		case services.CompanyPending:
			return c.Send(fmt.Sprintf(
				"⏳ *%s* is already waiting for approval.\n\nAn administrator will review your registration shortly.",
				company.Name))
		case services.CompanySuspended:
			return c.Send(fmt.Sprintf("⏸ *%s* is suspended. Contact the administrator.", company.Name))
		}
	}

	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateCompanySelfRegister, nil, 0); err != nil {
		return c.Send("Could not start registration. Try again shortly.")
	}

	return c.Send(
		"🏢 *Register your company*\n\nSend your company name.\n\nYou'll be able to add products as soon as an administrator approves your registration.",
		keyboards.CancelKeyboard(), tb.ModeMarkdown)
}

// handleText captures the company name during the self-registration flow.
// HandleSelfRegisterText consumes a company name while the owner is in the
// self-registration flow. It is a no-op in any other state.
func (h *registrationHandler) HandleSelfRegisterText(c tb.Context) (bool, error) {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetCurrentState(ctx, userID)
	if err != nil || state != fsm.StateCompanySelfRegister {
		return false, nil
	}

	name := strings.TrimSpace(c.Text())
	if name == "" || len(name) < 2 {
		return true, c.Send("Please send your company name (at least 2 characters).")
	}
	if len(name) > 120 {
		return true, c.Send("That name is too long. Please use 120 characters or fewer.")
	}

	// Self-registration is public: the sender is a company owner, not staff, so
	// there is no workspace on their Telegram account. New registrations land
	// in the oldest workspace (the original operator's tenant), which is where
	// the legacy flow has always put them.
	ws, err := h.supabase.DefaultWorkspaceID(ctx)
	if err != nil {
		return true, c.Send("❌ Registration is not configured yet. Please try again later.")
	}
	company, err := h.supabase.SelfRegisterCompany(ctx, ws, name, "", userID)
	if err != nil {
		return true, c.Send("❌ Could not register: " + err.Error())
	}

	h.fsm.ClearState(ctx, userID)

	return true, c.Send(fmt.Sprintf(
		"⏳ *Registration submitted*\n\nCompany: *%s*\nStatus: waiting for administrator approval\n\nAn admin will review your registration. You'll get access to the catalogue once it's approved.",
		company.Name),
		keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}
