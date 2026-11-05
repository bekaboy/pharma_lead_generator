package handlers

import (
	"context"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The contacts stage.
//
// Contacts are not entered one question at a time. They are a list of other
// people: there is nothing to ask per row that a spreadsheet does not answer
// better, and asking would mean a hundred round trips for a hundred pharmacies.
// So the stage offers only a template or an upload, and the existing staged
// import does the work.
//
// StateContacts exists so the funnel can tell whether an operator is mid-onboarding
// and offer to continue, which is what makes a dropped session recoverable.

func (h *AdminHandler) startContacts(c tb.Context, ctx context.Context) error {
	org, ok := h.orgFor(ctx, c)
	if !ok {
		return h.noOrgMessage(c)
	}

	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateContacts, map[string]string{
		"company_id": org.ID,
		"org_short":  services.ShortID(org.ID),
	}, 0); err != nil {
		return c.Send("❌ Could not start: " + err.Error())
	}
	return h.renderContactsChoice(c, ctx)
}

// continueContacts re-enters the contacts stage. Unlike the product builder
// there is no per-row question to resume, so it simply re-renders the choice.
func (h *AdminHandler) continueContacts(c tb.Context, ctx context.Context, userID int64, _ *services.FSMState) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The setup session expired. Open an organisation to carry on.")
	}
	if state.Data["company_id"] == "" {
		h.fsm.ClearState(ctx, userID)
		return h.noOrgMessage(c)
	}
	return h.renderContactsChoice(c, ctx)
}

// handleContactsText treats a typed answer during the contacts stage as either
// "done" or a sign the operator wants out of the funnel.
// HandleContactsText is the router entry point for the contacts stage.
func (h *AdminHandler) HandleContactsText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	switch strings.ToLower(strings.TrimSpace(text)) {
	case "cancel":
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled.")
	case "done", "skip", "later":
		return h.renderReadyReview(c, ctx)
	case "template":
		return h.renderFormatChooser(c, templateContacts)
	}
	return c.Send("Send a contacts file, or *done* to see the summary.", tb.ModeMarkdown)
}

// handleContactImportApply is called after a contact file has been imported, so
// the funnel continues from the product stage rather than dead-ending.
func (h *AdminHandler) afterContactImport(c tb.Context, ctx context.Context) error {
	h.fsm.ClearState(ctx, c.Sender().ID)
	return h.renderReadyReview(c, ctx)
}
