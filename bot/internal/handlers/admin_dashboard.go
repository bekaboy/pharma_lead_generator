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

// The admin dashboard. It replaces a plain-text list of commands, which made
// the operator read a cheat sheet and type a command with arguments rather than
// press a button. Every cell here routes to a handler that already existed, so
// the buttons and the commands cannot drift apart.

const (
	dashNewOrg         = "dash:neworg"
	dashOrgs           = "dash:orgs"
	dashImport         = "dash:import"
	dashStaff          = "dash:staff"
	dashLicences       = "dash:licences"
	dashLicenceView    = "dash:lic:view"
	dashLicenceMissing = "dash:lic:missing"
	dashTemplate       = "dash:template"
	dashResume         = "dash:resume"
	dashHome           = "dash:home"
	dashPending        = "dash:pending"
	dashProducts       = "dash:products"
	dashContacts       = "dash:contacts"
	dashChannel        = "dash:channel"
	dashReport         = "dash:report"
	dashLeads          = "dash:leads"

	dashNewProduct    = "dash:newproduct"
	dashProductSearch = "dash:productsearch"

	cbAdminCancel = "admcancel"
)

func (h *AdminHandler) renderDashboard(c tb.Context) error {
	ctx := context.Background()
	h.clearLicenceUploadState(ctx, c.Sender().ID)

	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}
	counts, err := h.supabase.CountCompaniesByStatus(ctx, ws)
	if err != nil {
		return c.Send("Could not load the dashboard. Try again shortly.")
	}
	staff, _ := h.supabase.ListStaff(ctx, ws)

	var lines []string
	lines = append(lines, "🛠 *Admin*", "")
	lines = append(lines, fmt.Sprintf("Organisations: %d active · %d pending · %d suspended",
		counts[services.CompanyActive], counts[services.CompanyPending], counts[services.CompanySuspended]))
	lines = append(lines, fmt.Sprintf("Admins: %d", len(staff)))
	if missing, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: ws, MissingLicense: true, IncludeSuspended: true, Limit: 1,
	}); err == nil {
		lines = append(lines, fmt.Sprintf("Licences missing: %d", missing.Total))
	}

	// The pending queue is the one thing that needs a decision and is otherwise
	// invisible, because nothing else in the system is blocked while it waits.
	pending, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: ws, Status: services.CompanyPending, Limit: 50,
	})
	if err == nil && !pending.Empty() {
		lines = append(lines, "", fmt.Sprintf("⏳ *%d waiting for approval*", pending.Total))
	}

	// A half-finished session is invisible otherwise, and the operator is left
	// guessing whether their last answer was saved. The database check covers
	// the case where Redis lost the cursor but the organisation still exists.
	resuming := h.inOnboarding(c) || h.hasIncompleteProfile(ctx, ws)
	if resuming {
		lines = append(lines, "", "⏳ *You have an unfinished setup.*")
	}

	markup := dashboardMarkup(resuming, !pending.Empty())

	// No RemoveKeyboard here. Telegram resolves a reply_markup carrying both
	// remove_keyboard and inline_keyboard in favour of removing the keyboard,
	// and the buttons are then silently dropped: the operator sees a bare text
	// message and concludes the dashboard has no buttons.
	return c.Send(strings.Join(lines, "\n"), markup, tb.ModeMarkdown)
}

// inOnboarding reports whether the sender is mid-wizard.
//
// The state is cleared by cancel, so this is genuinely "is there something to
// come back to" rather than a stale flag.
func (h *AdminHandler) inOnboarding(c tb.Context) bool {
	state, err := h.fsm.GetCurrentState(context.Background(), c.Sender().ID)
	if err != nil {
		return false
	}
	switch state {
	case fsm.StateCompanySetup, fsm.StateProductCreate, fsm.StateProductImage, fsm.StateContacts,
		fsm.StateProductPaste, fsm.StateProductRawEdit, fsm.StateProductReview,
		fsm.StateOrgEditField, fsm.StateProductEditField, fsm.StateOrgLicenceUpload:
		return true
	}
	return false
}

// hasIncompleteProfile reports whether any organisation was created but never
// finished, even when the Redis cursor is gone. It backs Continue setup.
func (h *AdminHandler) hasIncompleteProfile(ctx context.Context, ws string) bool {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID:       ws,
		ProfileIncomplete: true,
		IncludeSuspended:  true,
		Limit:             1,
	})
	return err == nil && !page.Empty()
}

// handleDashboardCell routes a dashboard button to the existing handler for that
// area, so the dashboard is a menu rather than a second implementation.
func (h *AdminHandler) handleDashboardCell(c tb.Context, data string) error {
	ctx := context.Background()

	// Every branch answers the callback first: Telegram shows a spinner on the
	// button until it is answered, and an unanswered button looks broken.
	respond := func() error { return c.Respond(&tb.CallbackResponse{}) }

	switch data {
	case dashNewOrg:
		if err := respond(); err != nil {
			return err
		}
		return h.startNewOrgWizard(c)
	case dashOrgs:
		if err := respond(); err != nil {
			return err
		}
		return h.handleOrgsPaged(c)
	case dashImport:
		if err := respond(); err != nil {
			return err
		}
		return h.handleImportHelp(c)
	case dashStaff:
		if err := respond(); err != nil {
			return err
		}
		return h.handleStaff(c)
	case dashLicences:
		if err := respond(); err != nil {
			return err
		}
		return h.renderLicenceMenu(c)
	case dashLicenceView:
		if err := respond(); err != nil {
			return err
		}
		return h.renderLicenceList(c, 0, true)
	case dashLicenceMissing:
		if err := respond(); err != nil {
			return err
		}
		return h.renderLicenceList(c, 0, false)
	case dashTemplate:
		if err := respond(); err != nil {
			return err
		}
		return h.renderTemplateChooser(c)
	case dashProducts:
		if err := respond(); err != nil {
			return err
		}
		return h.renderProductsEntry(c, ctx)
	case dashContacts:
		if err := respond(); err != nil {
			return err
		}
		return h.renderContactsMenu(c, ctx)
	case dashNewProduct:
		if err := respond(); err != nil {
			return err
		}
		return h.renderNewProductOrgPicker(c, 0)
	case dashProductSearch:
		if err := respond(); err != nil {
			return err
		}
		return h.startProductSearch(c)
	case dashChannel:
		if err := respond(); err != nil {
			return err
		}
		return h.handleChannelCommand(c)
	case dashReport:
		if err := respond(); err != nil {
			return err
		}
		return h.renderOrgReportPicker(c, 0)
	case dashLeads:
		return h.handleDashboardLeads(c)

	case dashPending:
		if err := respond(); err != nil {
			return err
		}
		return h.renderPending(c, ctx)
	case dashHome:
		if err := respond(); err != nil {
			return err
		}
		h.fsm.ClearState(ctx, c.Sender().ID)
		return h.renderDashboard(c)
	case dashResume:
		if err := respond(); err != nil {
			return err
		}
		return h.resumeOnboarding(c, ctx)
	case cbAdminCancel:
		if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
			return err
		}
		h.fsm.ClearState(ctx, c.Sender().ID)
		return h.renderDashboard(c)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action", ShowAlert: true})
}

func (h *AdminHandler) renderTemplateChooser(c tb.Context) error {
	return Screen{
		Text: "📊 *Templates*\n\n" +
			"Download a template, fill it in, and send the file back.\n" +
			"Everything is previewed before it is written.",
		Markup: templateChooserMarkup(),
	}.Send(c)
}

func templateChooserMarkup() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "📦 Products", Data: "tplhelp:products"},
		tb.Btn{Text: "👥 Contacts", Data: "tplhelp:contacts"},
	)
	inlineRow(m, backRow()...)
	return m
}

// handleDashboard is the /admin entry point: a menu, not a cheat sheet.
func (h *AdminHandler) handleDashboard(c tb.Context) error {
	return h.renderAdminEntry(c)
}

// renderAdminEntry installs the persistent reply keyboard before showing the
// inline dashboard. Telegram cannot put a reply keyboard and an inline keyboard
// in one message, so the menu is sent once and then survives every later
// screen; admin screens never remove it.
func (h *AdminHandler) renderAdminEntry(c tb.Context) error {
	if err := c.Send("🛠 *Admin menu*\n\nUse the keyboard below, or the buttons in the next message.",
		keyboards.AdminMenu(), tb.ModeMarkdown); err != nil {
		return err
	}
	return h.renderDashboard(c)
}

// handleMenuText routes the persistent admin keyboard. It is called from the
// single text router, so a label is registered once and cannot collide with the
// owner menu.
func (h *AdminHandler) handleMenuText(c tb.Context) (bool, error) {
	if h.authz == nil || !h.authz.IsAdmin(context.Background(), c.Sender().ID) {
		return false, nil
	}
	ctx := context.Background()
	switch strings.TrimSpace(c.Text()) {
	case keyboards.AdminHomeLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.renderDashboard(c)
	case keyboards.AdminOrgsLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.handleOrgsPaged(c)
	case keyboards.AdminImportsLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.handleImportHelp(c)
	case keyboards.AdminReportsLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.renderOrgReportPicker(c, 0)
	case keyboards.AdminStaffLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.handleStaff(c)
	case keyboards.AdminChannelLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.handleChannelCommand(c)
	case keyboards.AdminHelpLabel:
		h.fsm.ClearState(ctx, c.Sender().ID)
		return true, h.handleHelp(c)
	}
	return false, nil
}

// adminPromptKeyboard is the inline pair used by the builders: Skip is only
// offered where the current question can be left blank. A reply keyboard here
// would send its label as text and collide with the owner-flow handlers that
// own the same button labels.
func adminPromptKeyboard(skipData string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 2)
	if skipData != "" {
		row = append(row, tb.Btn{Text: "⏭️ Skip", Data: skipData})
	}
	row = append(row, tb.Btn{Text: "❌ Cancel", Data: cbAdminCancel})
	inlineRow(m, row...)
	return m
}

// dashboardMarkup builds the button grid.
//
// It is separated from rendering so a test can assert the dashboard actually
// carries buttons, which is otherwise impossible without a live Telegram
// context. The rows are appended with inlineRow rather than built with
// ReplyMarkup.Inline, which assigns instead of appending and would keep only
// the last row.
func dashboardMarkup(resuming, hasPending bool) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}

	inlineRow(m,
		tb.Btn{Text: "➕ New organisation", Data: dashNewOrg},
		tb.Btn{Text: "📊 Reports", Data: dashReport},
	)
	inlineRow(m,
		tb.Btn{Text: "➕ New product", Data: dashNewProduct},
		tb.Btn{Text: "👥 Customer contacts", Data: dashContacts},
	)
	inlineRow(m,
		tb.Btn{Text: "📥 Imports", Data: dashImport},
		tb.Btn{Text: "🏢 Organisations", Data: dashOrgs},
	)
	inlineRow(m,
		tb.Btn{Text: "👥 Staff", Data: dashStaff},
		tb.Btn{Text: "📣 Channel", Data: dashChannel},
	)
	inlineRow(m,
		tb.Btn{Text: "📄 Licences", Data: dashLicences},
		tb.Btn{Text: "🔍 Product search", Data: dashProductSearch},
	)
	if resuming || hasPending {
		var row []tb.Btn
		if resuming {
			row = append(row, tb.Btn{Text: "⏯ Continue setup", Data: dashResume})
		}
		if hasPending {
			row = append(row, tb.Btn{Text: "⏳ Approve organisations", Data: dashPending})
		}
		inlineRow(m, row...)
	}
	return m
}

// renderProductsEntry is the hidden products entry point.
//
// The dashboard now offers New product and Product search instead, but the
// route stays for old callback payloads and command fallbacks. The organisation
// is resolved from whatever the operator last opened, so the common case is a
// single tap. With nothing active it offers a picker rather than silently
// choosing one, because products landing in the wrong catalogue are worse than
// an extra tap.
func (h *AdminHandler) renderProductsEntry(c tb.Context, ctx context.Context) error {
	if org, ok := h.orgFor(ctx, c); ok {
		return h.renderProductChoice(c, org)
	}
	return h.renderProductOrgPicker(c, ctx)
}
