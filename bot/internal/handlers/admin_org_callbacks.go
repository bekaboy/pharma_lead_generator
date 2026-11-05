package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// handleOrgCallback dispatches the inline-keyboard actions produced by the
// organisation views.
//
// Every button carries an acknowledgement first, because Telegram shows a spinner
// on the button until the handler replies. Without that the operator taps a
// button and is told nothing happened while a database round trip is in flight.
func (h *AdminHandler) handleOrgCallback(c tb.Context, data string) error {
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	ctx := context.Background()

	switch parts[0] {
	case "orgs":
		return h.handleOrgListCallback(c, parts, ctx)
	case "org":
		return h.handleOrgEntityCallback(c, parts, ctx)
	case "orge":
		return h.handleOrgEditCallback(c, parts, ctx)
	case "orgd":
		return h.handleOrgDeleteCallback(c, parts, ctx)
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// handleOrgListCallback handles the list-level actions: paging and the
// search/new buttons.
func (h *AdminHandler) handleOrgListCallback(c tb.Context, parts []string, ctx context.Context) error {
	action := parts[1]

	switch action {
	case "page":
		offset := 0
		if len(parts) > 2 {
			if n, err := strconv.Atoi(parts[2]); err == nil && n >= 0 {
				offset = n
			}
		}
		include, search := orgPageOptions(parts[3:])
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgsPage(c, search, "", include, offset)

	case "all", "active":
		include := action == "all"
		_, search := orgPageOptions(parts[2:])
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgsPage(c, search, "", include, 0)

	case "next", "prev":
		// Legacy payloads from messages sent before paging carried an offset.
		offset := 0
		if action == "next" {
			offset = services.DefaultPageSize
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgsPage(c, "", "", false, offset)

	case "search":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startOrgSearch(c)

	case "new":
		// The button starts the wizard rather than printing a command to type.
		// An operator who pressed a button expects to answer questions, not to
		// be told the syntax of a command.
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startNewOrgWizard(c)

	case "lic", "licv", "licm":
		offset := 0
		if len(parts) > 2 {
			offset = services.ParseIntDefault(parts[2], 0)
		}
		if offset < 0 {
			offset = 0
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		if action == "licv" {
			return h.renderLicenceList(c, offset, true)
		}
		return h.renderLicenceList(c, offset, false)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// handleOrgEntityCallback handles per-organisation buttons.
func (h *AdminHandler) handleOrgEntityCallback(c tb.Context, parts []string, ctx context.Context) error {
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	shortID := parts[1]
	// A payload may carry no action at all, which means "open the profile".
	action := "view"
	if len(parts) > 2 {
		action = parts[2]
	}

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), shortID)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	switch action {
	case "view", "":
		// "view" is the default. Several screens build an organisation button,
		// and a payload without an action segment used to be answered with
		// "Bad action", because this handler requires three segments. Defaulting
		// here means a two-segment payload opens the profile rather than
		// failing, and an explicit "view" is preferred so the intent is clear.
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgProfile(c, comp)

	case "edit":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgEditMenu(c, comp.ID)

	case "setup":
		if err := c.Respond(&tb.CallbackResponse{Text: "Setting up " + comp.Name}); err != nil {
			return err
		}
		// Re-enter through the command handler so there is exactly one code path
		// that starts the wizard, and the inline button and the typed command
		// cannot drift apart.
		return h.handleOrgSetupCommandWithID(c, comp.ID)

	case "lic":
		if err := c.Respond(&tb.CallbackResponse{Text: "Licence for " + comp.Name}); err != nil {
			return err
		}
		return h.sendOrgLicence(c, comp)

	case "licup":
		if err := c.Respond(&tb.CallbackResponse{Text: "Attach the licence"}); err != nil {
			return err
		}
		return h.startOrgLicenceUpload(c, comp)

	case "active":
		if err := c.Respond(&tb.CallbackResponse{Text: "Activated"}); err != nil {
			return err
		}
		if err := h.supabase.SetCompanyStatus(ctx, comp.ID, services.CompanyActive, c.Sender().ID); err != nil {
			return c.Send("❌ " + err.Error())
		}
		return h.renderOrgsPageWithNotice(c, fmt.Sprintf("✅ *%s* activated.", escapeMD(comp.Name)), "", "", false, 0)

	case "deactivate":
		if err := c.Respond(&tb.CallbackResponse{Text: "Deactivated"}); err != nil {
			return err
		}
		if err := h.supabase.SetCompanyStatus(ctx, comp.ID, services.CompanySuspended, c.Sender().ID); err != nil {
			return c.Send("❌ " + err.Error())
		}
		return h.renderOrgsPageWithNotice(c, fmt.Sprintf("⏸ *%s* deactivated. It is hidden from the default list; use Show deactivated to find it again.", escapeMD(comp.Name)), "", "", false, 0)

	case "del":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.confirmOrgDelete(c, comp)

	case "import", "products":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgProductsMenu(c, comp)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// orgPageOptions reads the trailing ":all" and ":s=<query>" segments of a
// paging payload. They are optional, so an older two-segment button still
// renders the default list.
func orgPageOptions(parts []string) (include bool, search string) {
	for _, part := range parts {
		switch {
		case part == "all":
			include = true
		case strings.HasPrefix(part, "s="):
			search = strings.TrimPrefix(part, "s=")
		}
	}
	return include, search
}

// handleOrgEditCallback dispatches the field picker: "orge:<short>:menu" opens
// it, "orge:<short>:<field>" starts that field's prompt.
func (h *AdminHandler) handleOrgEditCallback(c tb.Context, parts []string, ctx context.Context) error {
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	short := parts[1]
	action := "menu"
	if len(parts) > 2 {
		action = parts[2]
	}

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	if action == "menu" {
		return h.showOrgEditMenu(c, comp.ID)
	}
	return h.startOrgEditField(c, comp.ID, action)
}

// handleOrgDeleteCallback is the confirmation: "orgd:<short>" asks,
// "orgd:<short>:yes" deletes, "orgd:<short>:no" returns to the card.
func (h *AdminHandler) handleOrgDeleteCallback(c tb.Context, parts []string, ctx context.Context) error {
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	short := parts[1]
	action := ""
	if len(parts) > 2 {
		action = parts[2]
	}

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	switch action {
	case "":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.confirmOrgDelete(c, comp)
	case "yes":
		if err := c.Respond(&tb.CallbackResponse{Text: "Deleting…"}); err != nil {
			return err
		}
		return h.deleteOrg(c, comp)
	case "no":
		if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
			return err
		}
		return h.showOrgProfile(c, comp)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
}
