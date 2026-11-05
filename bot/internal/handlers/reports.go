package handlers

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Reports read the customer timeline and channel posts; they never recount
// anything from the message text.

func (h *AdminHandler) handleReportCommand(c tb.Context) error {
	return h.renderOrgReportPicker(c, 0)
}

func (h *AdminHandler) handleReportCallback(c tb.Context, data string) error {
	payload := strings.TrimPrefix(data, "rep:")
	switch {
	case strings.HasPrefix(payload, "orgs:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(payload, "orgs:"), 0)
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgReportPicker(c, offset)
	case strings.HasPrefix(payload, "r:"):
		short := reportShortID(strings.TrimPrefix(payload, "r:"))
		if short == "" {
			return c.Respond(&tb.CallbackResponse{Text: "Bad report link", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgReport(c, short)
	case strings.HasPrefix(payload, "o:"):
		short := reportShortID(strings.TrimPrefix(payload, "o:"))
		if short == "" {
			return c.Respond(&tb.CallbackResponse{Text: "Bad report link", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderOrgReport(c, short)
	case strings.HasPrefix(payload, "csv:"):
		short := reportShortID(strings.TrimPrefix(payload, "csv:"))
		if short == "" {
			return c.Respond(&tb.CallbackResponse{Text: "Bad report link", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.sendOrgReportCSV(c, short)
	case strings.HasPrefix(payload, "prod:"):
		short := reportShortID(strings.TrimPrefix(payload, "prod:"))
		if short == "" {
			return c.Respond(&tb.CallbackResponse{Text: "Bad report link", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.sendOrgProductCSV(c, short)
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown report", ShowAlert: true})
	}
}

func reportShortID(payload string) string {
	return strings.TrimSpace(strings.SplitN(payload, ":", 2)[0])
}

func (h *AdminHandler) renderOrgReportPicker(c tb.Context, offset int) error {
	if offset < 0 {
		offset = 0
	}
	page, err := h.supabase.FindCompanies(context.Background(), services.CompanyQuery{
		WorkspaceID:      h.workspaceID(c),
		IncludeSuspended: true,
		Offset:           offset,
		Limit:            services.DefaultPageSize,
	})
	if err != nil {
		return c.Send("Could not load organisations.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	if page.Empty() {
		if offset > 0 {
			return h.renderOrgReportPicker(c, 0)
		}
		return c.Send("🏢 No organisations yet.", nextStepHint("🏠 Dashboard", dashHome), tb.ModeMarkdown)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📊 *Organisation reports* — %s\n\n", page.Range())
	b.WriteString("Pick an organisation to see its all-time profile, contacts, engagement and catalogue.\n\n")
	b.WriteString("Reports are all time. Use the CSV buttons for the summary or product list.")

	markup := &tb.ReplyMarkup{}
	for _, org := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(org.Name),
			Data: "rep:o:" + services.ShortID(org.ID),
		})
	}
	prev := max(0, offset-services.DefaultPageSize)
	next := offset + services.DefaultPageSize
	var nav []tb.Btn
	if page.HasPrev() {
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: fmt.Sprintf("rep:orgs:%d", prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: fmt.Sprintf("rep:orgs:%d", next)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup, homeButton())
	return SendChunked(c, b.String(), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderOrgReport(c tb.Context, short string) error {
	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if err != nil {
		return c.Send("No organisation with that id.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	report, err := h.supabase.OrgReportFor(ctx, comp.ID)
	if err != nil {
		return c.Send("Could not load that report.", errorButtons(dashReport), tb.ModeMarkdown)
	}
	report.GeneratedAt = time.Now()
	return SendChunked(c, orgReportText(report), orgReportMarkup(short), tb.ModeMarkdown)
}

func (h *AdminHandler) sendOrgReportCSV(c tb.Context, short string) error {
	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if err != nil {
		return c.Send("No organisation with that id.")
	}
	report, err := h.supabase.OrgReportFor(ctx, comp.ID)
	if err != nil {
		return c.Send("Could not load that report.")
	}
	data, err := services.OrgReportCSV(report)
	if err != nil {
		return c.Send("Could not build the CSV: " + err.Error())
	}
	doc := &tb.Document{
		File:     tb.FromReader(bytes.NewReader(data)),
		FileName: fmt.Sprintf("report-%s.csv", services.ShortID(comp.ID)),
		MIME:     "text/csv",
		Caption:  fmt.Sprintf("Organisation report — %s — all time", comp.Name),
	}
	return c.Send(doc)
}

func (h *AdminHandler) sendOrgProductCSV(c tb.Context, short string) error {
	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if err != nil {
		return c.Send("No organisation with that id.")
	}
	products, err := h.supabase.ReportProducts(ctx, comp.ID)
	if err != nil {
		return c.Send("Could not load that product list.")
	}
	data, err := services.OrgReportProductsCSV(products)
	if err != nil {
		return c.Send("Could not build the CSV: " + err.Error())
	}
	doc := &tb.Document{
		File:     tb.FromReader(bytes.NewReader(data)),
		FileName: fmt.Sprintf("products-%s.csv", services.ShortID(comp.ID)),
		MIME:     "text/csv",
		Caption:  fmt.Sprintf("Products — %s — %d", comp.Name, len(products)),
	}
	return c.Send(doc)
}

func orgReportText(r *services.OrgReport) string {
	generated := r.GeneratedAt
	if generated.IsZero() {
		generated = time.Now()
	}
	status := reportValue(r.Status, "unknown")
	license := reportValue(r.LicenseNumber, "")
	if r.LicenseType != "" {
		if license == "" {
			license = r.LicenseType
		} else {
			license += " (" + r.LicenseType + ")"
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📊 *Organisation report — %s*\n", escapeMD(r.CompanyName))
	fmt.Fprintf(&b, "All time · generated %s\n\n", generated.UTC().Format("02 Jan 2006"))

	b.WriteString("*Organisation*\n")
	fmt.Fprintf(&b, "Type: %s · Status: %s\n", escapeMD(services.OrgTypeLabel(r.OrgType)), escapeMD(status))
	fmt.Fprintf(&b, "Location: %s\n", escapeMD(reportValue(r.Location, "not set")))
	fmt.Fprintf(&b, "Phone: %s · Email: %s\n", escapeMD(reportValue(r.Phone, "not set")),
		escapeMD(reportValue(r.Email, "not set")))
	fmt.Fprintf(&b, "TIN: %s · Licence: %s\n", escapeMD(reportValue(r.TINNumber, "not set")),
		escapeMD(reportValue(license, "not set")))
	fmt.Fprintf(&b, "Licence expires: %s\n", escapeMD(formatLicenceDate(r.LicenseExpiresAt)))
	fmt.Fprintf(&b, "Profile complete: %s · Promotions paused: %s\n\n",
		yesNoLabel(r.ProfileComplete), yesNoLabel(r.PromotionsPaused))

	b.WriteString("*Contacts*\n")
	fmt.Fprintf(&b, "Total: %d · Opted in: %d · Telegram reachable: %d\n",
		r.ContactsTotal, r.ContactsOptedIn, r.TelegramReachable)
	fmt.Fprintf(&b, "Telegram opted in: %d · Consent withdrawn: %d\n\n",
		r.TelegramOptedIn, r.ConsentWithdrawn)

	b.WriteString("*Engagement*\n")
	fmt.Fprintf(&b, "Leads: %d · Replies: %d · Channel posts: %d\n\n",
		r.Leads, r.Replies, r.ChannelPosts)

	b.WriteString("*Catalogue*\n")
	fmt.Fprintf(&b, "Products: %d — medicines: %d · equipment: %d · general: %d\n",
		r.ProductsTotal, r.Medicines, r.Equipment, r.General)
	fmt.Fprintf(&b, "Status: draft %d · submitted %d · approved %d · rejected %d\n\n",
		r.Draft, r.Submitted, r.Approved, r.Rejected)

	b.WriteString("*Data quality*\n")
	fmt.Fprintf(&b, "Missing price: %d · Out of stock: %d · Missing image: %d\n",
		r.WithoutPrice, r.OutOfStock, r.MissingImage)
	fmt.Fprintf(&b, "Expiring within 30 days: %d · within 90 days: %d · Expired: %d\n\n",
		r.Expiring30, r.Expiring90, r.Expired)

	b.WriteString("*Top categories*\n")
	if len(r.TopCategories) == 0 {
		b.WriteString("No categories recorded.\n\n")
	} else {
		for _, item := range r.TopCategories {
			fmt.Fprintf(&b, "• %s — %d\n", escapeMD(item.Name), item.Count)
		}
		b.WriteString("\n")
	}

	b.WriteString("*Next actions*\n")
	actions := reportActions(r)
	for _, action := range actions {
		fmt.Fprintf(&b, "• %s\n", action)
	}
	return strings.TrimRight(b.String(), "\n")
}

func orgReportMarkup(short string) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📄 Summary CSV", Data: "rep:csv:" + short},
		tb.Btn{Text: "📦 Product CSV", Data: "rep:prod:" + short},
	)
	inlineRow(markup,
		tb.Btn{Text: "🏢 Organisations", Data: "rep:orgs:0"},
		homeButton(),
	)
	return markup
}

func reportValue(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func yesNoLabel(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func reportActions(r *services.OrgReport) []string {
	var actions []string
	if r.WithoutPrice > 0 {
		actions = append(actions, fmt.Sprintf("Review %d product(s) with no price.", r.WithoutPrice))
	}
	if r.OutOfStock > 0 {
		actions = append(actions, fmt.Sprintf("Restock or review %d out-of-stock product(s).", r.OutOfStock))
	}
	if r.MissingImage > 0 {
		actions = append(actions, fmt.Sprintf("Add images to %d product(s).", r.MissingImage))
	}
	if r.Expiring30+r.Expiring90 > 0 {
		actions = append(actions, fmt.Sprintf("Review %d product(s) expiring within 90 days.", r.Expiring30+r.Expiring90))
	}
	if r.ContactsTotal == 0 {
		actions = append(actions, "Add or import customer contacts.")
	}
	if len(actions) > 3 {
		actions = actions[:3]
	}
	if len(actions) == 0 {
		return []string{"No immediate data-quality actions."}
	}
	return actions
}

// handleDashboardLeads is the dashboard's "Leads" cell.
func (h *AdminHandler) handleDashboardLeads(c tb.Context) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.handleLeads(c)
}

func (h *AdminHandler) handleLeads(c tb.Context) error {
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}
	leads, err := h.supabase.RecentLeads(context.Background(), ws, 20)
	if err != nil {
		return c.Send("Could not load leads.")
	}
	if len(leads) == 0 {
		return c.Send("No leads or replies yet.")
	}

	var b strings.Builder
	b.WriteString("👥 *Recent leads*\n\n")
	for _, l := range leads {
		who := l.BuyerName
		if who == "" {
			who = l.Phone
		}
		b.WriteString(fmt.Sprintf("• *%s* — %s\n  %s · %s · %s\n",
			escapeMD(who), escapeMD(leadLabel(l.EventType)),
			escapeMD(l.CompanyName), escapeMD(l.Phone),
			l.CreatedAt.UTC().Format("02 Jan 15:04")))
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📊 Reports", Data: "dash:report"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)
	return c.Send(b.String(), markup, tb.ModeMarkdown)
}

func leadLabel(eventType string) string {
	switch eventType {
	case services.EventQuoteRequested:
		return "quote requested"
	case services.EventCallbackRequested:
		return "callback requested"
	case services.EventInterest:
		return "interested"
	case services.EventReplyReceived:
		return "replied"
	case services.EventConsentWithdrawn:
		return "opted out"
	default:
		return eventType
	}
}

// SendDigest builds and delivers today's summary. force skips the once-a-day
// check so /digest can be used for a smoke test.
func (h *AdminHandler) SendDigest(ctx context.Context, force bool) error {
	if !h.cfg.AdminDigestEnabled && !force {
		return nil
	}

	spaces, err := h.supabase.ListWorkspaces(ctx)
	if err != nil {
		return err
	}

	for _, w := range spaces {
		if !force {
			due, err := h.supabase.DigestDue(ctx, w.ID, time.Now())
			if err != nil || !due {
				continue
			}
		}
		since := time.Now().Add(-24 * time.Hour)
		if last, err := h.supabase.LastDigestAt(ctx, w.ID); err == nil && last != nil && !force {
			since = *last
		}
		d, err := h.supabase.BuildDigest(ctx, w.ID, since)
		if err != nil {
			log.Printf("digest %s: build failed: %v", w.Name, err)
			continue
		}

		var b strings.Builder
		b.WriteString("☀️ *Daily summary*\n\n")
		fmt.Fprintf(&b, "⏳ Pending approvals: *%d*\n", d.PendingApprovals)
		fmt.Fprintf(&b, "🏭 Importers needing an update: *%d*\n", d.StaleImporterCount)
		if len(d.StaleImporters) > 0 {
			fmt.Fprintf(&b, "   %s\n", escapeMD(strings.Join(d.StaleImporters, ", ")))
		}
		fmt.Fprintf(&b, "👥 Wholesalers not on Telegram: *%d*\n", d.UnlinkedWholesalers)
		fmt.Fprintf(&b, "🔔 New leads: *%d*\n", d.NewLeads)
		fmt.Fprintf(&b, "🚫 Opt-outs: *%d*\n", d.OptOuts)

		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: "👥 Leads", Data: "dash:leads"},
			tb.Btn{Text: "📊 Reports", Data: "dash:report"},
		)

		admins, _ := h.supabase.WorkspaceAdmins(ctx, w.ID)
		for _, chatID := range admins {
			if _, err := h.bot.Send(tb.ChatID(chatID), b.String(), markup, tb.ModeMarkdown); err != nil {
				log.Printf("digest %s: send to %d failed: %v", w.Name, chatID, err)
			}
		}
		if err := h.supabase.RecordDigest(ctx, w.ID, d); err != nil {
			log.Printf("digest %s: record failed: %v", w.Name, err)
		}
		log.Printf("digest %s: sent (pending=%d stale=%d unlinked=%d leads=%d optouts=%d)",
			w.Name, d.PendingApprovals, d.StaleImporterCount, d.UnlinkedWholesalers, d.NewLeads, d.OptOuts)
	}
	return nil
}

// StartDigestScheduler runs the in-process daily digest at 07:00 UTC.
// Free Render has no cron, so the process schedules itself; the audit row
// makes it once per UTC day across restarts.
func (h *AdminHandler) StartDigestScheduler(ctx context.Context) {
	if !h.cfg.AdminDigestEnabled {
		return
	}

	// Calculate time until next 07:00 UTC
	next7AM := func() time.Duration {
		now := time.Now().UTC()
		next := time.Date(now.Year(), now.Month(), now.Day(), 7, 0, 0, 0, time.UTC)
		if now.After(next) {
			next = next.Add(24 * time.Hour)
		}
		return next.Sub(now)
	}

	// Initial delay to align with 07:00 UTC
	select {
	case <-ctx.Done():
		return
	case <-time.After(next7AM()):
	}

	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()

	for {
		if err := h.SendDigest(ctx, false); err != nil {
			log.Printf("digest: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *AdminHandler) handleDigestCommand(c tb.Context) error {
	if err := h.SendDigest(context.Background(), true); err != nil {
		return c.Send("Could not send the digest: " + err.Error())
	}
	return c.Send("✅ Digest sent to the admin chats.")
}

// handleRetry retries a failed or expired message by message ID.
// Usage: /retry <message_id>
func (h *AdminHandler) handleRetry(c tb.Context) error {
	ctx := context.Background()
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}
	a := args(c)
	if len(a) < 1 {
		return c.Send("Usage: /retry <message_id>")
	}
	messageID := a[0]

	// Get the message from the API
	_, apiKey, _, err := h.supabase.WorkspaceSender(ctx, ws)
	if err != nil {
		return c.Send("Could not resolve workspace credentials: " + err.Error())
	}
	if apiKey == "" {
		return c.Send("Workspace has no API key configured.")
	}

	client := services.NewHTTPSMSClient(h.cfg.HTTPSMSAPIURL, apiKey, "")
	resp, err := client.RetryMessage(ctx, messageID)
	if err != nil {
		return c.Send("Retry failed: " + err.Error())
	}
	return c.Send("✅ Message " + resp.ID + " queued for retry.\nStatus: " + resp.Status)
}

// handleStats shows workspace statistics.
// Usage: /stats
func (h *AdminHandler) handleStats(c tb.Context) error {
	ctx := context.Background()
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}

	// Get stats from the API
	_, apiKey, _, err := h.supabase.WorkspaceSender(ctx, ws)
	if err != nil {
		return c.Send("Could not resolve workspace credentials: " + err.Error())
	}
	if apiKey == "" {
		return c.Send("Workspace has no API key configured.")
	}

	client := services.NewHTTPSMSClient(h.cfg.HTTPSMSAPIURL, apiKey, "")
	stats, err := client.GetStats(ctx)
	if err != nil {
		return c.Send("Could not fetch stats: " + err.Error())
	}

	text := "📊 *Workspace Statistics*\n\n" +
		"*Organisations:* " + strconv.Itoa(stats.OrgsActive) + " active, " + strconv.Itoa(stats.OrgsPending) + " pending, " + strconv.Itoa(stats.OrgsSuspended) + " suspended\n" +
		"*Products:* " + strconv.Itoa(stats.ProductsTotal) + " total (" + strconv.Itoa(stats.ProductsApproved) + " approved, " + strconv.Itoa(stats.ProductsPending) + " pending, " + strconv.Itoa(stats.ProductsRejected) + " rejected)\n" +
		"*Messages (7 days):* " + strconv.Itoa(stats.MessagesSent7d) + " sent, " + strconv.Itoa(stats.MessagesFailed7d) + " failed, " + strconv.Itoa(stats.MessagesPending) + " pending\n" +
		"*Opt-outs (7 days):* " + strconv.Itoa(stats.OptOuts7d) + "\n" +
		"*Pending approvals:* " + strconv.Itoa(stats.PendingApprovals) + "\n" +
		"*CSV files:* " + strconv.Itoa(stats.CsvFiles) + " (" + strconv.Itoa(stats.CsvContacts) + " contacts)\n"
	return c.Send(text, tb.ModeMarkdown)
}

// handleWebhookTest shows recent inbound webhook payloads.
// Usage: /webhook/test [limit]
func (h *AdminHandler) handleWebhookTest(c tb.Context) error {
	ctx := context.Background()
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}
	a := args(c)
	limit := 10
	if len(a) > 0 {
		if n, err := strconv.Atoi(a[0]); err == nil && n > 0 && n <= 50 {
			limit = n
		}
	}

	_, apiKey, _, err := h.supabase.WorkspaceSender(ctx, ws)
	if err != nil {
		return c.Send("Could not resolve workspace credentials: " + err.Error())
	}
	if apiKey == "" {
		return c.Send("Workspace has no API key configured.")
	}

	client := services.NewHTTPSMSClient(h.cfg.HTTPSMSAPIURL, apiKey, "")
	payloads, err := client.GetWebhookTest(ctx, limit)
	if err != nil {
		return c.Send("Could not fetch webhook test data: " + err.Error())
	}

	if len(payloads) == 0 {
		return c.Send("No inbound webhook payloads found.")
	}

	var b strings.Builder
	b.WriteString("🔍 *Last " + strconv.Itoa(len(payloads)) + " inbound webhook payloads:*\n\n")
	for i, p := range payloads {
		b.WriteString(strconv.Itoa(i+1) + ". *" + p.From + "* → " + p.To + "\n")
		b.WriteString("   Content: " + escapeMD(p.Content) + "\n")
		b.WriteString("   Workspace: " + p.WorkspaceID + "\n")
		b.WriteString("   Time: " + p.ReceivedAt.Format("2006-01-02 15:04:05") + "\n\n")
	}
	return c.Send(b.String(), tb.ModeMarkdown)
}


// handleSendCommand sends a message immediately or schedules it for later.
// Usage: /send [at <RFC3339_time>] <contact> <message>
// Examples:
//   /send +251911223344 Hello world
//   /send at 2026-11-05T09:00:00Z +251911223344 Hello world
func (h *AdminHandler) handleSendCommand(c tb.Context) error {
	ctx := context.Background()
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}

	a := args(c)
	if len(a) < 2 {
		return c.Send("Usage: /send [at <RFC3339_time>] <contact> <message>")
	}

	var sendAt *time.Time
	contactIdx := 0

	if a[0] == "at" && len(a) >= 4 {
		if t, err := time.Parse(time.RFC3339, a[1]); err == nil {
			sendAt = &t
			contactIdx = 2
		} else {
			return c.Send("Invalid time format. Use RFC3339 (e.g., 2026-11-05T09:00:00Z)")
		}
	}

	if contactIdx+1 >= len(a) {
		return c.Send("Usage: /send [at <RFC3339_time>] <contact> <message>")
	}

	contact := a[contactIdx]
	message := strings.Join(a[contactIdx+1:], " ")

	_, apiKey, _, err := h.supabase.WorkspaceSender(ctx, ws)
	if err != nil {
		return c.Send("Could not resolve workspace credentials: " + err.Error())
	}
	if apiKey == "" {
		return c.Send("Workspace has no API key configured.")
	}

	client := services.NewHTTPSMSClient(h.cfg.HTTPSMSAPIURL, apiKey, "")
	var resp *services.SMSSendResponse
	if sendAt != nil {
		resp, err = client.SendScheduled(ctx, contact, message, fmt.Sprintf("bot-send-%d", time.Now().Unix()), sendAt)
	} else {
		resp, err = client.SendSMS(ctx, contact, message, fmt.Sprintf("bot-send-%d", time.Now().Unix()))
	}
	if err != nil {
		return c.Send("Send failed: " + err.Error())
	}

	if sendAt != nil {
		return c.Send("✅ Message scheduled for " + sendAt.Format(time.RFC3339) + "\nID: " + resp.ID + "\nStatus: " + resp.Status)
	}
	return c.Send("✅ Message sent\nID: " + resp.ID + "\nStatus: " + resp.Status)
}


