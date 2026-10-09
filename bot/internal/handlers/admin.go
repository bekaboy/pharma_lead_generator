package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/httpsms/telegram-bot/internal/authz"
	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// AdminHandler exposes organisation, staff and broadcast administration.
//
// Every route is registered through Authorizer.GuardAdmin, so there is no way
// to add an admin command that skips the check.
type AdminHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
	authz    *authz.Authorizer
}

func NewAdminHandler(bot *tb.Bot, supabase *services.SupabaseClient, manager *fsm.Manager, az *authz.Authorizer) *AdminHandler {
	return &AdminHandler{bot: bot, supabase: supabase, fsm: manager, authz: az}
}

func (h *AdminHandler) RegisterRoutes() {
	g := h.authz.GuardAdmin
	h.bot.Handle("/admin", g(h.handleDashboard))
	h.bot.Handle("/orgs", g(h.handleOrgs))
	h.bot.Handle("/org", g(h.handleOrg))
	h.bot.Handle("/org/new", g(h.handleOrgNew))
	h.bot.Handle("/org/approve", g(h.handleOrgApprove))
	h.bot.Handle("/org/suspend", g(h.handleOrgSuspend))
	h.bot.Handle("/org/restore", g(h.handleOrgRestore))
	h.bot.Handle("/org/delete", g(h.handleOrgDelete))
	h.bot.Handle("/submissions", g(h.handleSubmissions))
	h.bot.Handle("/submission", g(h.handleSubmission))
	h.bot.Handle("/templates", g(h.handleTemplates))
	h.bot.Handle("/template", g(h.handleTemplate))
	h.bot.Handle("/staff", g(h.handleStaff))
	h.bot.Handle("/staff/add", g(h.handleStaffAdd))
	h.bot.Handle("/staff/remove", g(h.handleStaffRemove))
	h.bot.Handle("/staff/role", g(h.handleStaffRole))
}

// args returns the words after the command, e.g. /org approve CODE -> ["approve","CODE"]
func args(c tb.Context) []string {
	fields := strings.Fields(c.Text())
	if len(fields) < 2 {
		return nil
	}
	return fields[1:]
}

func (h *AdminHandler) handleDashboard(c tb.Context) error {
	ctx := context.Background()

	counts, err := h.supabase.CountCompaniesByStatus(ctx)
	if err != nil {
		return c.Send("Could not load organisations.")
	}

	staff, _ := h.supabase.ListStaff(ctx)

	msg := fmt.Sprintf(`🛠 *Admin*

Organisations: %d active · %d pending · %d suspended
Admins: %d

/orgs — list organisations
/org/new — create one for a company
/org approve CODE — approve a pending organisation
/org CODE — details
/staff — manage admins`,
		counts[services.CompanyActive], counts[services.CompanyPending],
		counts[services.CompanySuspended], len(staff))

	return c.Send(msg, keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) handleOrgs(c tb.Context) error {
	ctx := context.Background()
	filter := ""
	if a := args(c); len(a) > 0 {
		filter = strings.ToLower(a[0])
		if filter != services.CompanyPending && filter != services.CompanyActive && filter != services.CompanySuspended {
			return c.Send("Filter must be one of: pending, active, suspended.")
		}
	}

	orgs, err := h.supabase.ListCompaniesByStatus(ctx, filter)
	if err != nil {
		return c.Send("Could not load organisations.")
	}
	if len(orgs) == 0 {
		if filter == "" {
			return c.Send("No organisations yet. Use /org new to create the first one.")
		}
		return c.Send("No organisations with that status.")
	}

	var sb strings.Builder
	sb.WriteString("🏢 *Organisations*\n\n")
	for i, o := range orgs {
		if i >= 20 {
			fmt.Fprintf(&sb, "\n…and %d more\n", len(orgs)-20)
			break
		}
		bound := "✅ bound"
		if o.TelegramChatID == 0 {
			bound = "⏳ awaiting owner"
		}
		fmt.Fprintf(&sb, "%d. *%s* — `%s`\n   %s\n", i+1, o.Name, o.InviteCode, bound)
	}
	return c.Send(sb.String(), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) handleOrg(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: /org <invite code>")
	}

	ctx := context.Background()
	orgs, err := h.supabase.ListCompaniesByStatus(ctx, "")
	if err != nil {
		return c.Send("Could not load organisations.")
	}

	want := strings.ToUpper(strings.TrimSpace(a[0]))
	var org *services.Company
	for i := range orgs {
		if strings.EqualFold(orgs[i].InviteCode, want) {
			org = &orgs[i]
			break
		}
	}
	if org == nil {
		return c.Send("No organisation with that invite code.")
	}

	meds, _ := h.supabase.ListMedicines(ctx, org.ID)
	buyers, _ := h.supabase.CountBuyers(ctx, org.ID, map[string]string{})
	campaigns, _ := h.supabase.ListCampaigns(ctx, org.ID)

	status := "pending"
	bound := "no — awaiting registration"
	if org.TelegramChatID != 0 {
		bound = "yes"
	}

	msg := fmt.Sprintf(`🏢 *%s*
Code: %s
Chat bound: %s
Products: %d
Consented contacts: %d
Campaigns: %d`,
		org.Name, org.InviteCode, bound, len(meds), buyers, len(campaigns))
	_ = status

	if len(campaigns) > 0 {
		msg += fmt.Sprintf("\n\nLatest: %s (%d sent)", campaigns[0].Status, campaigns[0].RecipientCount)
	}

	return c.Send(msg, keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

// handleOrgNew creates an organisation and returns the invite code the company
// owner will send as /start <code>.
func (h *AdminHandler) handleOrgNew(c tb.Context) error {
	ctx := context.Background()

	name := ""
	if a := args(c); len(a) > 1 {
		name = strings.Join(a[1:], " ")
	}
	if name == "" {
		return c.Send("Usage: /org new <company name>")
	}

	org, err := h.supabase.CreateCompany(ctx, name, "", c.Sender().ID)
	if err != nil {
		return c.Send("Could not create the organisation: " + err.Error())
	}

	return c.Send(fmt.Sprintf(
		"✅ Created *%s*\n\nInvite code: `%s`\n\nSend this to the owner:\n  /start %s\n\nThey will be pending until you run:\n  /org approve %s",
		org.Name, org.InviteCode, org.InviteCode, org.InviteCode))
}

func (h *AdminHandler) changeStatus(c tb.Context, status, success string) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /org " + strings.TrimPrefix(c.Text(), "/") + " <invite code>")
	}
	code := strings.ToUpper(strings.TrimSpace(a[0]))

	org, err := h.findOrg(c, code)
	if err != nil {
		return c.Send(err.Error())
	}

	ctx := context.Background()
	if err := h.supabase.SetCompanyStatus(ctx, org.ID, status, c.Sender().ID); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("No such organisation.")
		}
		return c.Send("Could not update: " + err.Error())
	}

	// Tell the applicant. An admin decision that only the admin can see leaves
	// the owner waiting indefinitely with no idea what happened.
	h.notifyOwner(ctx, org, status)

	return c.Send(fmt.Sprintf("%s *%s*", success, org.Name))
}

// notifyOwner sends the applicant a Telegram message about a status decision.
// Failures are logged, never surfaced: the admin action already succeeded and
// must not be reported as failed because a notification could not be delivered.
func (h *AdminHandler) notifyOwner(ctx context.Context, org *services.Company, status string) {
	if org == nil || org.TelegramChatID == 0 {
		return
	}

	var text string
	switch status {
	case services.CompanyActive:
		text = fmt.Sprintf("✅ *%s* has been approved by an administrator.\n\nYou now have access to the catalogue.\nSend /products to get started.",
			org.Name)
	case services.CompanySuspended:
		text = fmt.Sprintf("⏸ *%s* has been suspended.\n\nPlease contact the administrator.", org.Name)
	default:
		text = fmt.Sprintf("ℹ️ *%s* status changed to `%s`.", org.Name, status)
	}

	_, err := h.bot.Send(&tb.User{ID: org.TelegramChatID}, text, tb.ModeMarkdown)
	if err != nil {
		log.Printf("could not notify owner of %s (chat %d): %v", org.Name, org.TelegramChatID, err)
		return
	}
	log.Printf("notified owner of %s about status %s", org.Name, status)
}

func (h *AdminHandler) handleOrgApprove(c tb.Context) error {
	return h.changeStatus(c, services.CompanyActive, "✅ Approved")
}

func (h *AdminHandler) handleOrgSuspend(c tb.Context) error {
	return h.changeStatus(c, services.CompanySuspended, "⏸ Suspended")
}

func (h *AdminHandler) handleOrgRestore(c tb.Context) error {
	return h.changeStatus(c, services.CompanyPending, "↩️ Back to pending")
}

func (h *AdminHandler) handleOrgDelete(c tb.Context) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /org delete <invite code>")
	}

	org, err := h.findOrg(c, strings.ToUpper(strings.TrimSpace(a[0])))
	if err != nil {
		return c.Send(err.Error())
	}

	if err := h.supabase.SoftDeleteCompany(context.Background(), org.ID, c.Sender().ID); err != nil {
		return c.Send("Could not delete: " + err.Error())
	}
	return c.Send(fmt.Sprintf("🗑 *%s* removed. Campaign history is preserved.", org.Name))
}

func (h *AdminHandler) findOrg(c tb.Context, code string) (*services.Company, error) {
	orgs, err := h.supabase.ListCompaniesByStatus(context.Background(), "")
	if err != nil {
		return nil, fmt.Errorf("could not load organisations")
	}
	for i := range orgs {
		if strings.EqualFold(orgs[i].InviteCode, code) {
			return &orgs[i], nil
		}
	}
	return nil, fmt.Errorf("no organisation with that invite code")
}

// ===================== Product review =====================

func (h *AdminHandler) handleSubmissions(c tb.Context) error {
	ctx := context.Background()

	companyFilter := ""
	if a := args(c); len(a) > 0 {
		orgs, err := h.supabase.ListCompaniesByStatus(ctx, "")
		if err != nil {
			return c.Send("Could not load organisations.")
		}
		want := strings.ToUpper(strings.TrimSpace(a[0]))
		for i := range orgs {
			if strings.EqualFold(orgs[i].InviteCode, want) {
				companyFilter = orgs[i].ID
				break
			}
		}
		if companyFilter == "" {
			return c.Send("No organisation with that invite code.")
		}
	}

	items, err := h.supabase.ListSubmissions(ctx, companyFilter, 25)
	if err != nil {
		return c.Send("Could not load submissions.")
	}

	total, _ := h.supabase.CountSubmissions(ctx)
	if len(items) == 0 {
		return c.Send("✅ No products are waiting for review.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📥 *%d awaiting review*\n\n", total)
	for i, m := range items {
		if i >= 15 {
			fmt.Fprintf(&sb, "\n…and %d more\n", len(items)-15)
			break
		}
		price := ""
		if m.Price > 0 {
			price = fmt.Sprintf(" — %.2f", m.Price)
		}
		fmt.Fprintf(&sb, "%d. *%s* (%s)%s\n   id `%s`\n", i+1, m.Name, m.CompanyName, price, m.ID)
	}
	sb.WriteString("\nApprove or reject:\n  /submission approve <id>\n  /submission reject <id> <reason>")

	return c.Send(sb.String(), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) handleSubmission(c tb.Context) error {
	a := args(c)
	if len(a) < 2 {
		return c.Send("Usage:\n  /submission approve <id>\n  /submission reject <id> <reason>")
	}

	verb := strings.ToLower(a[0])
	id := strings.TrimSpace(a[1])

	var reason string
	if len(a) > 2 {
		reason = strings.Join(a[2:], " ")
	}

	var approve bool
	switch verb {
	case "approve", "a":
		approve = true
	case "reject", "r":
		approve = false
		if reason == "" {
			return c.Send("A rejection needs a reason the company can act on.")
		}
	default:
		return c.Send("Use /submission approve <id> or /submission reject <id> <reason>")
	}

	if err := h.supabase.ReviewMedicine(context.Background(), id, approve, reason, c.Sender().ID); err != nil {
		return c.Send("Could not review: " + err.Error())
	}

	if approve {
		return c.Send("✅ Approved for promotion.")
	}
	return c.Send("❌ Rejected: " + reason)
}

// ===================== Templates =====================

func (h *AdminHandler) handleTemplates(c tb.Context) error {
	templates, err := h.supabase.ListAllTemplates(context.Background())
	if err != nil {
		return c.Send("Could not load templates.")
	}
	if len(templates) == 0 {
		return c.Send("No templates yet.\nAdd one:\n  /template save <name> | <handlebars body>")
	}

	var sb strings.Builder
	sb.WriteString("📝 *Templates*\n\n")
	for _, t := range templates {
		body := strings.ReplaceAll(strings.TrimSpace(t.Content), "\n", " ⏎ ")
		if len(body) > 60 {
			body = body[:60] + "…"
		}
		fmt.Fprintf(&sb, "• *%s*\n  %s\n", t.Name, body)
	}
	sb.WriteString("\n/save · /delete · /preview")
	return c.Send(sb.String(), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

// handleTemplate supports: save <name> | <body>, delete <name>, preview <name>
func (h *AdminHandler) handleTemplate(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage:\n  /template save <name> | <handlebars body>\n  /template delete <name>\n  /template preview <name>")
	}

	ctx := context.Background()
	verb := strings.ToLower(a[0])

	switch verb {
	case "save", "add", "set":
		raw := strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(c.Text()), "/template")), verb)
		name, body, ok := strings.Cut(strings.TrimSpace(raw), "|")
		if !ok {
			return c.Send("Use: /template save <name> | <handlebars body>")
		}
		if err := h.supabase.UpsertTemplate(ctx, name, body, c.Sender().ID); err != nil {
			return c.Send("Could not save: " + err.Error())
		}
		return c.Send(fmt.Sprintf("✅ Saved template *%s*", strings.TrimSpace(name)))

	case "delete", "remove", "rm":
		if len(a) < 2 {
			return c.Send("Usage: /template delete <name>")
		}
		if err := h.supabase.DeleteTemplate(ctx, a[1], c.Sender().ID); err != nil {
			return c.Send("Could not delete: " + err.Error())
		}
		return c.Send("🗑 Deleted.")

	case "preview", "show":
		if len(a) < 2 {
			return c.Send("Usage: /template preview <name>")
		}
		t, err := h.supabase.GetTemplate(ctx, strings.TrimSpace(a[1]))
		if err != nil || t == nil {
			return c.Send("No template with that name.")
		}
		return c.Send(fmt.Sprintf("*%s*\n\n```\n%s\n```", t.Name, t.Content))
	}

	return c.Send("Unknown action. Use save, delete or preview.")
}

// ===================== Staff =====================

func (h *AdminHandler) handleStaff(c tb.Context) error {
	staff, err := h.supabase.ListStaff(context.Background())
	if err != nil {
		return c.Send("Could not load admins.")
	}
	if len(staff) == 0 {
		return c.Send("No admins configured. Add yourself:\n/staff/add <telegram id>")
	}

	var sb strings.Builder
	sb.WriteString("👥 *Admins*\n\n")
	for _, s := range staff {
		name := s.Name
		if name == "" {
			name = fmt.Sprintf("%d", s.TelegramID)
		}
		fmt.Fprintf(&sb, "• *%s* — %s (`%d`)\n", name, s.Role, s.TelegramID)
	}
	return c.Send(sb.String(), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

func (h *AdminHandler) handleStaffAdd(c tb.Context) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /staff/add <telegram id> [role]")
	}

	ids := authz.ParseIDList(a[0])
	if len(ids) == 0 {
		return c.Send("That is not a valid Telegram user ID.")
	}
	role := "admin"
	if len(a) > 1 {
		role = strings.ToLower(a[1])
	}

	ctx := context.Background()
	for _, id := range ids {
		if err := h.supabase.AddStaff(ctx, id, role); err != nil {
			return c.Send("Could not add admin: " + err.Error())
		}
	}
	h.authz.Refresh(ctx)

	return c.Send(fmt.Sprintf("✅ Added %d admin(s).", len(ids)))
}

func (h *AdminHandler) handleStaffRemove(c tb.Context) error {
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /staff/remove <telegram id>")
	}
	ids := authz.ParseIDList(a[0])
	if len(ids) == 0 {
		return c.Send("That is not a valid Telegram user ID.")
	}

	// Refuse to remove the last admin, which would lock everyone out.
	ctx := context.Background()
	staff, _ := h.supabase.ListStaff(ctx)
	for _, id := range ids {
		if id == c.Sender().ID && len(staff) <= 1 {
			return c.Send("You are the only admin. Add another before removing yourself.")
		}
	}

	for _, id := range ids {
		if err := h.supabase.SetStaffActive(ctx, id, false); err != nil {
			return c.Send("Could not remove: " + err.Error())
		}
	}
	h.authz.Refresh(ctx)

	return c.Send(fmt.Sprintf("✅ Removed %d admin(s).", len(ids)))
}

func (h *AdminHandler) handleStaffRole(c tb.Context) error {
	a := args(c)
	if len(a) < 2 {
		return c.Send("Usage: /staff/role <telegram id> <admin|operator|viewer>")
	}
	ids := authz.ParseIDList(a[0])
	if len(ids) != 1 {
		return c.Send("Provide exactly one Telegram user ID.")
	}

	if err := h.supabase.SetStaffRole(context.Background(), ids[0], strings.ToLower(a[1])); err != nil {
		return c.Send("Could not set role: " + err.Error())
	}
	h.authz.Refresh(context.Background())

	return c.Send("✅ Role updated.")
}
