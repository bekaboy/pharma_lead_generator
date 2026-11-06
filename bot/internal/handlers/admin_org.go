package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Organisation CRUD, driven entirely by the admin.
//
// The bot is admin-only: the owner-facing flows (invite codes, /register, the
// company menu) are left in place but dormant. Everything here therefore
// assumes one operator working through a catalogue of hundreds of
// organisations, which is why every list is paged and every detail is reachable
// from an inline button rather than by typing an index.

// registerOrgRoutes wires the organisation commands. Every one goes through the
// admin guard, matching the existing RegisterRoutes discipline where there is no
// way to add an admin command that skips authorisation.
func (h *AdminHandler) registerOrgRoutes(g tb.MiddlewareFunc) {
	h.bot.Handle("/orgs", g(h.handleOrgsPaged))
	h.bot.Handle("/org", g(h.handleOrgCommand))
	h.bot.Handle("/org/new", g(h.handleOrgNewCommand))
	h.bot.Handle("/org/find", g(h.handleOrgFind))
	h.bot.Handle("/org/setup", g(h.handleOrgSetupCommand))
	h.bot.Handle("/licences", g(h.handleLicenses))
}

// handleOrgsPaged lists organisations with pagination and search.
//
// The legacy handleOrgs loaded up to 100 rows, printed the first 20 and reported
// "…and N more", which made every organisation past the twentieth unreachable.
func (h *AdminHandler) handleOrgsPaged(c tb.Context) error {
	filter := ""
	include := false
	pageNum := 1
	var searchWords []string

	a := args(c)
	for i, word := range a {
		lower := strings.ToLower(word)
		if lower == "" {
			continue
		}
		switch lower {
		case services.CompanyPending, services.CompanyActive:
			filter = lower
			continue
		case services.CompanySuspended, "deactivated":
			filter = services.CompanySuspended
			continue
		case "all":
			include = true
			continue
		}
		// Only the last word can be a page number, so "24 inch" stays a search.
		if i == len(a)-1 {
			if n, err := strconv.Atoi(word); err == nil && n > 0 {
				pageNum = n
				continue
			}
		}
		searchWords = append(searchWords, word)
	}

	// A status filter implies its own rows; "all" is the explicit way to see
	// deactivated organisations alongside the rest.
	if filter == services.CompanySuspended {
		include = true
	}
	paging := services.ParsePaging([]string{strconv.Itoa(pageNum)})
	return h.renderOrgsPage(c, strings.Join(searchWords, " "), filter, include, paging.Offset)
}

// renderOrgsPage draws one page of organisations with name-only buttons.
//
// The old buttons appended the location, which made two distributors in the
// same city indistinguishable once the label was truncated. Names are what the
// operator reads; the details are one tap away.
func (h *AdminHandler) renderOrgsPage(c tb.Context, search, filter string, include bool, offset int) error {
	return h.renderOrgsPageWithNotice(c, "", search, filter, include, offset)
}

func (h *AdminHandler) renderOrgsPageWithNotice(c tb.Context, notice, search, filter string, include bool, offset int) error {
	ctx := context.Background()

	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID:      h.workspaceID(c),
		Search:           search,
		Status:           filter,
		IncludeSuspended: include,
		Offset:           offset,
		Limit:            services.DefaultPageSize,
	})
	if err != nil {
		return c.Send("Could not load organisations.")
	}
	if page.Empty() {
		if offset > 0 {
			return h.renderOrgsPage(c, search, filter, include, 0)
		}
		if search != "" {
			return c.Send(fmt.Sprintf("No organisation matches %q.", search))
		}
		return c.Send("🏢 *No organisations yet.*\n\n"+
			"Create the first one and I will walk you through its details, "+
			"then help you add products and contacts.", onboardingButtons(), tb.ModeMarkdown)
	}

	title := "🏢 *Organisations*"
	if search != "" {
		title += fmt.Sprintf(" — %q", escapeMD(search))
	}
	if filter != "" {
		title += " — " + filter
	}

	var sb strings.Builder
	if notice != "" {
		fmt.Fprintf(&sb, "%s\n\n", notice)
	}
	fmt.Fprintf(&sb, "%s — %s\n\nTap an organisation to see its details.", title, page.Range())

	markup := &tb.ReplyMarkup{}
	for _, o := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: orgButtonLabel(o),
			Data: "org:" + services.ShortID(o.ID) + ":view",
		})
	}

	prev := offset - services.DefaultPageSize
	if prev < 0 {
		prev = 0
	}
	next := offset + services.DefaultPageSize
	nav := []tb.Btn{}
	if page.HasPrev() {
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: orgPageData("page", prev, include, search)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: orgPageData("page", next, include, search)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}

	if include {
		inlineRow(markup, tb.Btn{Text: "✅ Hide deactivated", Data: orgPageData("active", 0, false, search)})
	} else {
		inlineRow(markup, tb.Btn{Text: "⏸ Show deactivated", Data: orgPageData("all", 0, true, search)})
	}
	inlineRow(markup,
		tb.Btn{Text: "🔍 Search", Data: "orgs:search"},
		tb.Btn{Text: "➕ New", Data: "orgs:new"},
	)
	inlineRow(markup, homeButton())
	return SendChunked(c, sb.String(), markup, tb.ModeMarkdown)
}

// orgPageData encodes one paging action. The search term rides along so paging
// a filtered list stays filtered, within Telegram's 64-byte callback budget.
func orgPageData(action string, offset int, include bool, search string) string {
	data := fmt.Sprintf("orgs:%s:%d", action, offset)
	if include {
		data += ":all"
	}
	if search != "" {
		// Trim by runes, not bytes: slicing a UTF-8 name mid-character would
		// put an invalid sequence in the payload.
		runes := []rune(search)
		if len(runes) > 24 {
			runes = runes[:24]
		}
		data += ":s=" + string(runes)
	}
	if len(data) > 64 {
		// Cut by runes as well: a 24-rune search of multi-byte text can still
		// exceed 64 bytes, and a byte cut there leaves an invalid sequence in
		// callback_data, which Telegram rejects.
		runes := []rune(data)
		for len(string(runes)) > 64 {
			runes = runes[:len(runes)-1]
		}
		data = string(runes)
	}
	return data
}

func (h *AdminHandler) handleOrgFind(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: /org find <name>")
	}
	return h.searchOrgs(c, strings.Join(a, " "))
}

func (h *AdminHandler) searchOrgs(c tb.Context, search string) error {
	return h.renderOrgsPage(c, search, "", false, 0)
}

// handleOrgCommand dispatches /org <ref> <verb> [value].
func (h *AdminHandler) handleOrgCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage:\n" +
			"`/org <id>` — details\n" +
			"`/org new <name>` — create and start setup\n" +
			"`/org <id> set <field> <value>` — edit a field\n" +
			"`/org <id> status <pending|active|suspended>` — change status\n" +
			"`/org <id> products` — browse the catalogue\n" +
			"`/org <id> delete` — confirm permanent delete\n\n" +
			"An id is the 12-character code shown in listings.")
	}

	// Reserved subcommands come before the company lookup: "new", "find" and
	// "setup" are not organisation references. Rewriting the message lets the
	// sub-handlers keep their existing args(c) parsing instead of each growing
	// a second argument convention.
	if sub := orgSubcommand(a); sub != "" {
		rewriteCommandArgs(c, "/org", a[1:])
		switch sub {
		case "new":
			return h.handleOrgNewCommand(c)
		case "find":
			return h.handleOrgFind(c)
		case "setup":
			return h.handleOrgSetupCommand(c)
		}
	}

	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), a[0])
	if errors.Is(err, services.ErrNotFound) {
		return c.Send(fmt.Sprintf("No organisation matches %q.", a[0]))
	}
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	verb := "show"
	if len(a) > 1 {
		verb = strings.ToLower(a[1])
	}

	switch verb {
	case "show":
		return h.showOrgProfile(c, comp)
	case "set", "edit":
		return h.orgSetField(c, comp, a[2:])
	case "status":
		return h.orgSetStatus(c, comp, a[2:])
	case "delete":
		return h.confirmOrgDelete(c, comp)
	case "license", "licence":
		return h.sendOrgLicence(c, comp)
	case "products":
		return c.Send(fmt.Sprintf("Use `/products %s` to browse that catalogue.",
			services.ShortID(comp.ID)))
	default:
		return c.Send(fmt.Sprintf("Unknown action %q.\nUse: /org <id> set|status|delete", verb))
	}
}

func (h *AdminHandler) orgSetField(c tb.Context, comp *services.Company, rest []string) error {
	ctx := context.Background()

	if len(rest) < 2 {
		return c.Send("Usage: `/org <id> set <field> <value>`\n\nFields: " +
			"`" + strings.Join(services.EditableCompanyFields(), "`, `") + "`")
	}

	field := strings.ToLower(rest[0])
	// Join the remainder so a value containing spaces is preserved.
	value := strings.TrimSpace(strings.Join(rest[1:], " "))

	if _, err := h.supabase.UpdateCompanyProfile(ctx, h.workspaceID(c), comp.ID, c.Sender().ID,
		map[string]string{field: value}); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("That organisation no longer exists.")
		}
		return c.Send("❌ " + err.Error())
	}
	return h.showOrgProfile(c, comp)
}

func (h *AdminHandler) orgSetStatus(c tb.Context, comp *services.Company, rest []string) error {
	ctx := context.Background()
	if len(rest) == 0 {
		return c.Send("Usage: `/org <id> status pending|active|suspended`")
	}

	status := strings.ToLower(rest[0])
	if err := h.supabase.SetCompanyStatus(ctx, comp.ID, status, c.Sender().ID); err != nil {
		return c.Send("❌ " + err.Error())
	}
	return h.showOrgProfile(c, comp)
}

func (h *AdminHandler) showOrgProfile(c tb.Context, comp *services.Company) error {
	ctx := context.Background()

	// Remember this organisation so a file the operator attaches next lands on
	// it without having to restate which one they meant.
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))
	h.clearLicenceUploadState(ctx, c.Sender().ID)

	p, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	valueOrMissing := func(v string) string {
		v = strings.TrimSpace(v)
		if v == "" {
			return "_not set_"
		}
		return escapeMD(v)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🏢 *%s*\n", escapeMD(p.Name))
	fmt.Fprintf(&sb, "ID: `%s` · %s\n", services.ShortID(p.ID), statusLabel(p.Status))

	fmt.Fprintf(&sb, "Type: %s\n", valueOrMissing(services.OrgTypeLabel(p.OrgType)))
	fmt.Fprintf(&sb, "TIN: %s\n", valueOrMissing(p.TINNumber))
	fmt.Fprintf(&sb, "Address: %s\n", valueOrMissing(p.Address))
	fmt.Fprintf(&sb, "Phone: %s\n", valueOrMissing(p.Phone))
	sb.WriteString("\n")
	if p.LicenseMediaID != nil && strings.TrimSpace(*p.LicenseMediaID) != "" {
		sb.WriteString("📄 Licence: *attached*\n")
	} else {
		sb.WriteString("📄 Licence: *missing*\n")
	}

	fmt.Fprintf(&sb, "\n📦 Products: *%d*\n", p.ProductCount)
	fmt.Fprintf(&sb, "👥 Contacts: *%d*\n", p.ContactCount)

	short := services.ShortID(p.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit", Data: "orge:" + short + ":menu"},
		tb.Btn{Text: "📄 Licence", Data: "org:" + short + ":lic"},
	)
	if p.OrgType == services.OrgTypeImport {
		inlineRow(markup,
			tb.Btn{Text: "📦 Products", Data: "orgp:" + short},
			tb.Btn{Text: "🔗 Invite", Data: "orgi:" + short},
			tb.Btn{Text: "🔔 Nudge", Data: "orgp:" + short + ":nudge"},
		)
	} else {
		inlineRow(markup, tb.Btn{Text: "📦 Products", Data: "orgp:" + short})
	}
	if p.Status == services.CompanySuspended {
		inlineRow(markup, tb.Btn{Text: "✅ Activate", Data: "org:" + short + ":active"})
	} else {
		inlineRow(markup, tb.Btn{Text: "⏸ Deactivate", Data: "org:" + short + ":deactivate"})
	}
	inlineRow(markup,
		tb.Btn{Text: "🗑 Delete", Data: "orgd:" + short},
		homeButton(),
	)
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

func statusLabel(status string) string {
	switch status {
	case services.CompanyActive:
		return "✅ active"
	case services.CompanyPending:
		return "⏳ pending approval"
	case services.CompanySuspended:
		return "⏸ deactivated"
	}
	return status
}

// handleOrgNewCommand creates an organisation and immediately starts the same
// guided setup as the New button. A one-line command is still useful for bulk
// entry; without this it would leave a bare, half-filled organisation behind.
func (h *AdminHandler) handleOrgNewCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/org new <full name>`\n\n" +
			"Example: `/org new Acme Pharmaceuticals PLC`\n\n" +
			"The guided setup starts immediately after creation.")
	}

	ctx := context.Background()
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}
	name := strings.Join(a, " ")

	comp, err := h.supabase.CreateCompanyForAdmin(ctx, ws, name, c.Sender().ID)
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return c.Send("❌ " + err.Error())
		}
		return c.Send("❌ Could not create the organisation: " + err.Error())
	}

	return h.startCompanySetup(c, comp.ID)
}

// orgSubcommand reports whether the first argument is a reserved /org
// subcommand. Short ids are 12 hex characters, so no organisation reference can
// shadow these words.
func orgSubcommand(a []string) string {
	if len(a) == 0 {
		return ""
	}
	switch strings.ToLower(a[0]) {
	case "new", "find", "setup":
		return strings.ToLower(a[0])
	}
	return ""
}

// rewriteCommandArgs replaces the message text with "<root> <args>" so a
// sub-handler's args(c) sees the arguments it was written for.
func rewriteCommandArgs(c tb.Context, root string, rest []string) {
	if len(rest) == 0 {
		c.Message().Text = root
		return
	}
	c.Message().Text = root + " " + strings.Join(rest, " ")
}

// normalizeOrgAlias converts the help-documented "/org/<sub> <args>" spelling
// into "/org <sub> <args>". Telegram's command token cannot contain a second
// slash and telebot only matches \w+, so the alias would otherwise arrive as
// free text and be ignored.
func normalizeOrgAlias(text string) (string, bool) {
	if !strings.HasPrefix(text, "/org/") {
		return "", false
	}
	return "/org " + strings.TrimPrefix(text, "/org/"), true
}

func (h *AdminHandler) handleLicenses(c tb.Context) error {
	return h.renderLicenceMenu(c)
}

func licenceMenuMarkup() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "📄 With document", Data: dashLicenceView})
	inlineRow(m, tb.Btn{Text: "⚠️ Missing document", Data: dashLicenceMissing})
	inlineRow(m, backRow()...)
	return m
}

func (h *AdminHandler) renderLicenceMenu(c tb.Context) error {
	return Screen{
		Text:   "📄 Licences\n\nReview organisations with a licence document on file, or those still missing one.",
		Markup: licenceMenuMarkup(),
	}.Send(c)
}

func (h *AdminHandler) renderMissingLicences(c tb.Context, offset int) error {
	return h.renderLicenceList(c, offset, false)
}

func (h *AdminHandler) renderLicenceList(c tb.Context, offset int, hasLicense bool) error {
	if offset < 0 {
		offset = 0
	}

	query := services.CompanyQuery{
		WorkspaceID:      h.workspaceID(c),
		IncludeSuspended: true,
		Offset:           offset,
		Limit:            services.DefaultPageSize,
	}
	title := "⚠️ *Organisations missing a licence document*"
	prefix := "orgs:licm:"
	empty := "✅ *Every organisation has a licence document on file.*"
	retry := dashLicenceMissing
	if hasLicense {
		query.HasLicense = true
		title = "📄 *Organisations with a licence document*"
		prefix = "orgs:licv:"
		empty = "📄 *No organisations have a licence document on file yet.*"
		retry = dashLicenceView
	} else {
		query.MissingLicense = true
	}

	page, err := h.supabase.FindCompanies(context.Background(), query)
	if err != nil {
		return c.Send("❌ Could not load licences.", errorButtons(retry), tb.ModeMarkdown)
	}
	if page.Empty() {
		if offset > 0 {
			return h.renderLicenceList(c, 0, hasLicense)
		}
		return c.Send(empty, nextStepHint("↩ Licences", dashLicences), tb.ModeMarkdown)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s — %s\n\nTap one to open its licence details.", title, page.Range())

	markup := &tb.ReplyMarkup{}
	for _, org := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(org.Name),
			Data: "org:" + services.ShortID(org.ID) + ":lic",
		})
	}

	prev := offset - services.DefaultPageSize
	if prev < 0 {
		prev = 0
	}
	next := offset + services.DefaultPageSize
	var nav []tb.Btn
	if page.HasPrev() {
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: fmt.Sprintf("%s%d", prefix, prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: fmt.Sprintf("%s%d", prefix, next)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup, tb.Btn{Text: "↩ Licences", Data: dashLicences}, homeButton())
	return SendChunked(c, sb.String(), markup, tb.ModeMarkdown)
}

func daysUntil(t time.Time) int {
	return int(time.Until(t).Hours() / 24)
}

// orgButtonLabel names a button for an organisation. The details belong in the
// message body; appending them to the label made two organisations in the same
// city indistinguishable once the label was truncated.
func orgButtonLabel(o services.CompanySummary) string {
	return truncateLabel(o.Name)
}
