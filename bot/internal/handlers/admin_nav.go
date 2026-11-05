package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Shared navigation for the admin screens.
//
// Every one of these used to end in a line of text telling the operator which
// command to type, or in nothing at all. A screen that cannot be left is a
// dead end, and a screen that answers a button with a command has not really
// fixed anything: the operator still has to remember syntax, which is what the
// button was supposed to replace.

// homeButton returns a caller to the dashboard.
func homeButton() tb.Btn {
	return tb.Btn{Text: "🏠 Dashboard", Data: dashHome}
}

// backRow is the single "go back" affordance, appended as its own row so it
// never crowds the screen's own actions.
func backRow() []tb.Btn {
	return []tb.Btn{homeButton()}
}

// onboardingButtons is the first-run layout: the two things worth doing when
// there is nothing on file yet.
func onboardingButtons() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "➕ New organisation", Data: dashNewOrg})
	inlineRow(m, tb.Btn{Text: "📊 Get a template", Data: dashTemplate})
	inlineRow(m, backRow()...)
	return m
}

// errorButtons is what a failed load shows, so the operator is never left
// staring at an error with nothing to press.
func errorButtons(retryData string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	if retryData != "" {
		inlineRow(m, tb.Btn{Text: "🔄 Try again", Data: retryData})
	}
	inlineRow(m, backRow()...)
	return m
}

// nextStepHint names the single most useful next action for a screen, so the
// operator is never left to work out what to do from a bare list.
func nextStepHint(label, data string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: label, Data: data})
	inlineRow(m, backRow()...)
	return m
}

// handleStaffNavCallback backs the staff screen's buttons. Adding an admin needs
// a Telegram id, which cannot be a button, so it asks for exactly that one
// value and returns to the list rather than dropping the operator back at the
// dashboard.
func (h *AdminHandler) handleStaffNavCallback(c tb.Context, data string) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}

	switch {
	case data == "staff:new":
		if err := h.fsm.SetState(context.Background(), c.Sender().ID, fsm.StateStaffAdd, map[string]string{}, 0); err != nil {
			return c.Send("❌ Could not start the prompt: "+err.Error(), errorButtons(dashStaff), tb.ModeMarkdown)
		}
		return c.Send("➕ *Add an admin*\n\n"+
			"Send their Telegram id. They can find it from @userinfobot.\n\n"+
			"Send `cancel` to go back.", adminPromptKeyboard(""), tb.ModeMarkdown)
	case strings.HasPrefix(data, "staff:view:"):
		id, ok := parseStaffCallbackID(data, "staff:view:")
		if !ok {
			return h.handleStaff(c)
		}
		return h.renderStaffMember(c, id)
	case strings.HasPrefix(data, "staff:role:"):
		id, ok := parseStaffCallbackID(data, "staff:role:")
		if !ok {
			return h.handleStaff(c)
		}
		return h.renderStaffRolePicker(c, id)
	case strings.HasPrefix(data, "staff:setrole:"):
		rest := strings.TrimPrefix(data, "staff:setrole:")
		idText, role, ok := strings.Cut(rest, ":")
		if !ok || !staffRoleValid(role) {
			return h.handleStaff(c)
		}
		id, err := strconv.ParseInt(idText, 10, 64)
		if err != nil {
			return h.handleStaff(c)
		}
		return h.setStaffRoleFromCallback(c, id, role)
	case strings.HasPrefix(data, "staff:remove:"):
		id, ok := parseStaffCallbackID(data, "staff:remove:")
		if !ok {
			return h.handleStaff(c)
		}
		return h.confirmStaffRemoval(c, id)
	case strings.HasPrefix(data, "staff:rm:"):
		id, ok := parseStaffCallbackID(data, "staff:rm:")
		if !ok {
			return h.handleStaff(c)
		}
		return h.removeStaffFromCallback(c, id)
	default:
		return h.handleStaff(c)
	}
}

func parseStaffCallbackID(data, prefix string) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimPrefix(data, prefix), 10, 64)
	return id, err == nil
}

func staffRoleValid(role string) bool {
	switch role {
	case "admin", "operator", "viewer":
		return true
	}
	return false
}

func staffLabel(s services.Staff) string {
	label := strings.TrimSpace(s.Name)
	if label == "" {
		label = fmt.Sprintf("Telegram %d", s.TelegramID)
	}
	return truncateLabel(label)
}

func staffAdmins(staff []services.Staff) int {
	n := 0
	for _, s := range staff {
		if s.Role == "admin" {
			n++
		}
	}
	return n
}

func lastAdminBlocked(staff []services.Staff, target int64, newRole string) bool {
	if newRole == "admin" {
		return false
	}
	for _, s := range staff {
		if s.TelegramID == target && s.Role == "admin" {
			return staffAdmins(staff) <= 1
		}
	}
	return false
}

func (h *AdminHandler) findStaff(ctx context.Context, workspaceID string, id int64) (services.Staff, []services.Staff, error) {
	staff, err := h.supabase.ListStaff(ctx, workspaceID)
	if err != nil {
		return services.Staff{}, nil, err
	}
	for _, s := range staff {
		if s.TelegramID == id {
			return s, staff, nil
		}
	}
	return services.Staff{}, staff, services.ErrNotFound
}

func (h *AdminHandler) renderStaffMember(c tb.Context, id int64) error {
	s, _, err := h.findStaff(context.Background(), h.workspaceID(c), id)
	if errors.Is(err, services.ErrNotFound) {
		return h.handleStaff(c)
	}
	if err != nil {
		return c.Send("❌ Could not load that admin.", errorButtons(dashStaff), tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✏️ Change role", Data: fmt.Sprintf("staff:role:%d", s.TelegramID)},
		tb.Btn{Text: "🗑 Remove admin", Data: fmt.Sprintf("staff:remove:%d", s.TelegramID)},
	)
	inlineRow(markup, tb.Btn{Text: "◀ Back to admins", Data: "staff:list"})
	return c.Send(fmt.Sprintf("👤 *%s*\nTelegram `%d`\nRole: *%s*",
		escapeMD(staffLabel(s)), s.TelegramID, escapeMD(s.Role)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderStaffRolePicker(c tb.Context, id int64) error {
	s, _, err := h.findStaff(context.Background(), h.workspaceID(c), id)
	if errors.Is(err, services.ErrNotFound) {
		return h.handleStaff(c)
	}
	if err != nil {
		return c.Send("❌ Could not load that admin.", errorButtons(dashStaff), tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}
	for _, role := range []string{"admin", "operator", "viewer"} {
		label := role
		if role == s.Role {
			label = "✅ " + role
		}
		inlineRow(markup, tb.Btn{Text: label, Data: fmt.Sprintf("staff:setrole:%d:%s", id, role)})
	}
	inlineRow(markup, tb.Btn{Text: "◀ Back", Data: fmt.Sprintf("staff:view:%d", id)})
	return c.Send(fmt.Sprintf("✏️ *Change role for %s*\n\nCurrent role: *%s*",
		escapeMD(staffLabel(s)), escapeMD(s.Role)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) setStaffRoleFromCallback(c tb.Context, id int64, role string) error {
	ctx := context.Background()
	_, staff, err := h.findStaff(ctx, h.workspaceID(c), id)
	if err != nil {
		return c.Send("❌ Could not load that admin.", errorButtons(dashStaff), tb.ModeMarkdown)
	}
	if lastAdminBlocked(staff, id, role) {
		return c.Send("❌ That is the last admin. Add another admin before changing this role.",
			inlineRows([]tb.Btn{{Text: "◀ Back", Data: fmt.Sprintf("staff:view:%d", id)}}), tb.ModeMarkdown)
	}
	if err := h.supabase.SetStaffRole(ctx, h.workspaceID(c), id, role); err != nil {
		return c.Send("❌ Could not set role: "+err.Error(), errorButtons(dashStaff), tb.ModeMarkdown)
	}
	h.authz.Refresh(ctx)
	return h.renderStaffMember(c, id)
}

func (h *AdminHandler) confirmStaffRemoval(c tb.Context, id int64) error {
	s, staff, err := h.findStaff(context.Background(), h.workspaceID(c), id)
	if errors.Is(err, services.ErrNotFound) {
		return h.handleStaff(c)
	}
	if err != nil {
		return c.Send("❌ Could not load that admin.", errorButtons(dashStaff), tb.ModeMarkdown)
	}
	if lastAdminBlocked(staff, id, "") {
		return c.Send("❌ That is the last admin. Add another admin before removing this one.",
			inlineRows([]tb.Btn{{Text: "◀ Back", Data: fmt.Sprintf("staff:view:%d", id)}}), tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✅ Yes, remove", Data: fmt.Sprintf("staff:rm:%d", id)},
		tb.Btn{Text: "Cancel", Data: fmt.Sprintf("staff:view:%d", id)},
	)
	return c.Send(fmt.Sprintf("🗑 *Remove %s?*\n\nThey lose access immediately.",
		escapeMD(staffLabel(s))), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) removeStaffFromCallback(c tb.Context, id int64) error {
	ctx := context.Background()
	_, staff, err := h.findStaff(ctx, h.workspaceID(c), id)
	if err != nil {
		return c.Send("❌ Could not load that admin.", errorButtons(dashStaff), tb.ModeMarkdown)
	}
	if lastAdminBlocked(staff, id, "") {
		return c.Send("❌ That is the last admin. Add another admin before removing this one.",
			inlineRows([]tb.Btn{{Text: "◀ Back", Data: fmt.Sprintf("staff:view:%d", id)}}), tb.ModeMarkdown)
	}
	if err := h.supabase.SetStaffActive(ctx, h.workspaceID(c), id, false); err != nil {
		return c.Send("❌ Could not remove: "+err.Error(), errorButtons(dashStaff), tb.ModeMarkdown)
	}
	h.authz.Refresh(ctx)
	return h.handleStaff(c)
}

// startOrgSearch opens a free-text search over organisations.
//
// The search button used to answer with "Send `/org find <name>`", so pressing
// a button produced a command to type. The query is the one thing a button
// genuinely cannot supply, so this asks for it and runs the search in the text
// router rather than restating the syntax.
func (h *AdminHandler) startOrgSearch(c tb.Context) error {
	ctx := context.Background()
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateOrgSearch, map[string]string{}, 0); err != nil {
		return c.Send("❌ Could not start the search: " + err.Error())
	}
	return c.Send("🔍 *Search organisations*\n\nSend a name, address, TIN or invite code.\n\n"+
		"Send `cancel` to stop.", adminPromptKeyboard(""), tb.ModeMarkdown)
}

// HandleOrgSearchText runs a search typed into the search flow.
func (h *AdminHandler) HandleOrgSearchText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	term := strings.TrimSpace(text)
	if term == "" {
		return c.Send("Send something to search for, or `cancel`.")
	}
	if strings.EqualFold(term, "cancel") {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled.")
	}

	if err := h.fsm.ClearState(ctx, userID); err != nil {
		return c.Send("❌ " + err.Error())
	}
	return h.runOrgSearch(c, ctx, term)
}

// runOrgSearch renders the matches, or says plainly that there were none and
// what to do next, rather than leaving the operator at a blank screen.
func (h *AdminHandler) runOrgSearch(c tb.Context, ctx context.Context, term string) error {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: h.workspaceID(c),
		Search:      term, Limit: 20,
	})
	if err != nil {
		return c.Send("❌ The search failed.", errorButtons(dashOrgs), tb.ModeMarkdown)
	}
	if page.Empty() {
		return c.Send(fmt.Sprintf("🔍 No organisation matches *%s*.\n\n"+
			"Check the spelling, or create it as a new organisation.",
			escapeMD(term)),
			inlineRows(
				[]tb.Btn{{Text: "➕ New organisation", Data: dashNewOrg}},
				backRow(),
			), tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}
	for _, o := range page.Items {
		inlineRow(markup, tb.Btn{Text: truncateLabel(o.Name), Data: "org:" + services.ShortID(o.ID) + ":view"})
	}
	inlineRow(markup, backRow()...)

	return c.Send(fmt.Sprintf("🔍 *%d match(es) for %s*\n\nTap an organisation to see its details.",
		len(page.Items), escapeMD(term)), markup, tb.ModeMarkdown)
}
