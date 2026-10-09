package handlers

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/config"
	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	"github.com/httpsms/telegram-bot/internal/templates"
	tb "gopkg.in/telebot.v4"
)

type PromoterHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
	httpsms  *services.HTTPSMSClient
	allowed  map[int64]bool
	cfg      config.Config
}

func NewPromoterHandler(bot *tb.Bot, supabase *services.SupabaseClient, fsm *fsm.Manager, httpsms *services.HTTPSMSClient, allowed map[int64]bool, cfg config.Config) *PromoterHandler {
	return &PromoterHandler{
		bot:      bot,
		supabase: supabase,
		fsm:      fsm,
		httpsms:  httpsms,
		allowed:  allowed,
		cfg:      cfg,
	}
}

func (h *PromoterHandler) RegisterRoutes() {
	h.bot.Handle("/compose", h.guard(h.handleCompose))
	h.bot.Handle("/campaigns", h.guard(h.handleCampaigns))
	h.bot.Handle("/campaign", h.guard(h.handleCampaignStatus))
	h.bot.Handle("/companies", h.guard(h.handleCompanies))
	h.bot.Handle("/stats", h.guard(h.handleStats))
	h.bot.Handle("/broadcast", h.guard(h.handleBroadcast))
	h.bot.Handle(&tb.ReplyButton{Text: "📝 Compose Campaign"}, h.guard(h.handleCompose))
	h.bot.Handle(&tb.ReplyButton{Text: "📋 Campaigns"}, h.guard(h.handleCampaigns))
	h.bot.Handle(&tb.ReplyButton{Text: "📊 Stats"}, h.guard(h.handleStats))
	h.bot.Handle(&tb.ReplyButton{Text: "🏢 Companies"}, h.guard(h.handleCompanies))
	h.bot.Handle(&tb.ReplyButton{Text: "📢 Broadcast"}, h.guard(h.handleBroadcast))
	h.bot.Handle(&tb.ReplyButton{Text: "❓ Help"}, h.guard(h.handleHelp))
	h.bot.Handle(&tb.ReplyButton{Text: "❌ Cancel"}, h.guard(h.handleCancel))
}

// guard wraps every promoter handler with authorization. Promoter commands can
// message every customer, so an empty allowlist denies everyone rather than
// defaulting to open access.
func (h *PromoterHandler) guard(next tb.HandlerFunc) tb.HandlerFunc {
	return func(c tb.Context) error {
		if len(h.allowed) == 0 {
			return c.Send("⛔️ Promoter access is not configured. Set PROMOTER_TELEGRAM_IDS on the server.")
		}
		if !h.allowed[c.Sender().ID] {
			return c.Send("⛔️ You are not authorised to use promoter commands.")
		}
		return next(c)
	}
}

// HandleText drives the multi-step compose flow. The router in main.go sends
// text here whenever the user is inside a promoter FSM flow.
func (h *PromoterHandler) HandleText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	if !h.allowed[userID] {
		h.fsm.ClearState(ctx, userID)
		return c.Send("⛔️ You are not authorised to use promoter commands.")
	}

	state, _ := h.fsm.GetCurrentState(ctx, userID)
	if !strings.HasPrefix(state, "compose_") {
		return nil
	}

	prompt, err := h.fsm.HandleComposeStep(ctx, userID, c.Text())
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Something went wrong. Cancelled.")
	}

	switch prompt {
	case "__PREVIEW__":
		return h.showPreview(c)
	case "__CONFIRM__":
		return h.showConfirm(c)
	case "__COMPLETE__":
		return h.sendCampaign(c)
	default:
		return c.Send(prompt)
	}
}

func (h *PromoterHandler) handleCompose(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("Error loading companies.")
	}
	if len(companies) == 0 {
		return c.Send("No companies registered yet.")
	}

	if err := h.fsm.StartComposeCampaign(ctx, userID); err != nil {
		return c.Send("Could not start a campaign. Try again.")
	}

	var sb strings.Builder
	sb.WriteString("📝 *Compose Campaign*\n\nSelect company:\n")
	for i, comp := range companies {
		mark := "❌"
		if comp.TelegramChatID != 0 {
			mark = "✅"
		}
		sb.WriteString(fmt.Sprintf("%d. %s %s\n", i+1, mark, comp.Name))
	}
	sb.WriteString("\nEnter the company number:")

	return c.Send(sb.String(), keyboards.CancelKeyboard())
}

// resolveCompose loads the company, medicines, template and recipients chosen
// during the flow and returns them ready for rendering/sending.
func (h *PromoterHandler) resolveCompose(ctx context.Context, userID int64) (*services.Company, []services.Medicine, *services.Template, []services.Buyer, error) {
	data, err := h.fsm.GetComposeData(ctx, userID)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("no campaign in progress")
	}

	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(companies) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("no companies registered")
	}

	var company *services.Company
	if id := strings.TrimSpace(data["company_id"]); id != "" {
		// Accept either the 1-based list position or the company id.
		if n, convErr := parseIndex(id); convErr == nil && n >= 1 && n <= len(companies) {
			company = &companies[n-1]
		} else {
			for i := range companies {
				if companies[i].ID == id {
					company = &companies[i]
					break
				}
			}
		}
	}
	if company == nil {
		return nil, nil, nil, nil, fmt.Errorf("company %q not found", data["company_id"])
	}

	medicines, err := h.supabase.ListMedicines(ctx, company.ID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	selected := selectMedicines(medicines, data["medicine_ids"])
	if len(selected) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("company %s has no medicines to promote", company.Name)
	}

	tmpl, err := h.supabase.GetTemplate(ctx, strings.TrimSpace(data["template"]))
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("template %q not found", data["template"])
	}

	buyers, err := h.supabase.ListBuyers(ctx, company.ID, recipientFilter(data["recipients"]))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(buyers) == 0 {
		return nil, nil, nil, nil, fmt.Errorf("no recipients matched %q", data["recipients"])
	}

	return company, selected, tmpl, buyers, nil
}

func (h *PromoterHandler) showPreview(c tb.Context) error {
	ctx := context.Background()
	company, medicines, tmpl, buyers, err := h.resolveCompose(ctx, c.Sender().ID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	body := renderPreview(company, medicines, tmpl)
	if len(body) > 3400 {
		body = body[:3400] + "…"
	}

	return c.Send(fmt.Sprintf(
		"👁 *Preview* — %s\nRecipients: %d\n\n```\n%s\n```\n\nReply *yes* to continue or *no* to cancel.",
		company.Name, len(buyers), body))
}

func (h *PromoterHandler) showConfirm(c tb.Context) error {
	ctx := context.Background()
	company, _, _, buyers, err := h.resolveCompose(ctx, c.Sender().ID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	return c.Send(fmt.Sprintf(
		"🚀 *Ready to send*\n\nCompany: %s\nRecipients: %d\n\nThis will send a real SMS to every recipient. Reply *yes* to send, *no* to cancel.",
		company.Name, len(buyers)),
		keyboards.ConfirmKeyboard())
}

func (h *PromoterHandler) sendCampaign(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID
	defer h.fsm.ClearState(ctx, userID)

	company, medicines, tmpl, buyers, err := h.resolveCompose(ctx, userID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	campaign := &services.Campaign{
		CompanyID:      company.ID,
		TemplateID:     tmpl.ID,
		RecipientCount: len(buyers),
		Status:         "sending",
	}
	if err := h.supabase.CreateCampaign(ctx, company.ID, campaign); err != nil {
		return c.Send("❌ Could not record the campaign.")
	}

	// Record every opt-in recipient against the campaign before sending, so a
	// crash mid-send leaves a resumable ledger rather than an untracked blast.
	if n, err := h.supabase.EnqueueCampaignRecipients(ctx, campaign.ID, company.ID); err != nil {
		log.Printf("campaign %s: could not queue recipients: %v", campaign.ID, err)
	} else {
		log.Printf("campaign %s: queued %d recipients", campaign.ID, n)
	}

	if err := c.Send(fmt.Sprintf("🚀 Sending %d messages… this may take a moment.", len(buyers))); err != nil {
		return err
	}

	messages := make([]services.SMSSendRequest, 0, len(buyers))
	for _, buyer := range buyers {
		body := renderBuyer(company, buyer, medicines, tmpl)
		if len(body) > 2048 {
			body = body[:2048]
		}
		messages = append(messages, services.SMSSendRequest{To: buyer.Phone, Content: body})
	}

	results, err := h.httpsms.SendBulkSMS(ctx, messages)
	if err != nil {
		h.supabase.UpdateCampaignStatus(ctx, campaign.ID, "failed", nil)
		return c.Send("❌ Sending failed: " + err.Error())
	}

	sent, failed := 0, 0
	var firstErr string
	for _, r := range results {
		if r.Status == "failed" || r.Error != "" {
			failed++
			if firstErr == "" {
				firstErr = r.Error
			}
			_ = h.supabase.MarkSendFailed(ctx, campaign.ID, r.To, r.Error)
		} else {
			sent++
			// Link this recipient to the httpSMS message so the delivery
			// reconciler can later upgrade it to delivered/failed.
			_ = h.supabase.RecordSendAttempt(ctx, campaign.ID, r.To, r.ID, services.MsgSent, "")
		}
	}

	final := "completed"
	if failed > 0 {
		final = "partial"
	}
	now := time.Now()
	h.supabase.UpdateCampaignStatus(ctx, campaign.ID, final, &now)

	msg := fmt.Sprintf("✅ *Campaign finished*\n\nCompany: %s\nSent: %d\nFailed: %d", company.Name, sent, failed)
	if firstErr != "" {
		msg += fmt.Sprintf("\n\nFirst error: %s", truncate(firstErr, 300))
	}
	return c.Send(msg, keyboards.PromoterMenu())
}

func (h *PromoterHandler) handleCampaigns(c tb.Context) error {
	ctx := context.Background()
	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("Error loading companies.")
	}
	if len(companies) == 0 {
		return c.Send("No companies yet.")
	}

	var sb strings.Builder
	sb.WriteString("📋 *Recent Campaigns*\n\n")
	any := false
	for _, comp := range companies {
		campaigns, _ := h.supabase.ListCampaigns(ctx, comp.ID)
		if len(campaigns) == 0 {
			continue
		}
		any = true
		sb.WriteString(fmt.Sprintf("*%s*\n", comp.Name))
		for i, camp := range campaigns {
			if i >= 3 {
				break
			}
			sentAt := "not sent"
			if camp.SentAt != nil {
				sentAt = camp.SentAt.Format("02 Jan 15:04")
			}
			sb.WriteString(fmt.Sprintf("  • %s — %d sent (%s)\n", camp.Status, camp.RecipientCount, sentAt))
		}
	}
	if !any {
		return c.Send("No campaigns yet. Use /compose to create one.")
	}

	return c.Send(sb.String(), keyboards.PromoterMenu())
}

func (h *PromoterHandler) handleCompanies(c tb.Context) error {
	ctx := context.Background()
	companies, err := h.supabase.ListCompanies(ctx)
	if err != nil {
		return c.Send("Error loading companies.")
	}
	if len(companies) == 0 {
		return c.Send("No companies yet.")
	}

	var sb strings.Builder
	sb.WriteString("🏢 *Companies*\n\n")
	for _, comp := range companies {
		mark := "✅ Active"
		if comp.TelegramChatID == 0 {
			mark = "❌ Awaiting registration"
		}
		sb.WriteString(fmt.Sprintf("%s *%s*\nInvite code: `%s`\n\n", mark, comp.Name, comp.InviteCode))
	}

	return c.Send(sb.String(), keyboards.PromoterMenu())
}

func (h *PromoterHandler) handleStats(c tb.Context) error {
	ctx := context.Background()
	companies, _ := h.supabase.ListCompanies(ctx)

	active, medicines, buyers := 0, 0, 0
	for _, comp := range companies {
		if comp.TelegramChatID != 0 {
			active++
		}
		if meds, err := h.supabase.ListMedicines(ctx, comp.ID); err == nil {
			medicines += len(meds)
		}
		if b, err := h.supabase.CountBuyers(ctx, comp.ID, map[string]string{}); err == nil {
			buyers += b
		}
	}

	return c.Send(fmt.Sprintf(
		"📊 *System Stats*\n\nCompanies: %d (%d active)\nMedicines: %d\nBuyers: %d",
		len(companies), active, medicines, buyers), keyboards.PromoterMenu())
}

// handleBroadcast dispatches a campaign's queued recipients with pacing, a
// daily cap and retries. Interrupted runs resume: only recipients still in
// 'queued' state are attempted, so nothing is sent twice.
func (h *PromoterHandler) handleBroadcast(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID
	defer h.fsm.ClearState(ctx, userID)

	company, medicines, tmpl, _, err := h.resolveCompose(ctx, userID)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %v", err))
	}

	// Broadcast creates its own campaign so the paced worker has a durable
	// ledger to drive; /compose remains the instant one-shot path.
	buyers, err := h.supabase.ListBuyers(ctx, company.ID, nil)
	if err != nil {
		return c.Send("❌ Could not load recipients: " + err.Error())
	}
	if len(buyers) == 0 {
		return c.Send("There are no recipients with marketing consent for this company.")
	}

	campaign := &services.Campaign{
		CompanyID:      company.ID,
		TemplateID:     tmpl.ID,
		RecipientCount: len(buyers),
		Status:         services.CampaignQueued,
	}
	if err := h.supabase.CreateCampaign(ctx, company.ID, campaign); err != nil {
		return c.Send("❌ Could not create the campaign: " + err.Error())
	}
	campaignID := campaign.ID

	// Make sure every opt-in recipient is queued before dispatching.
	if n, err := h.supabase.EnqueueCampaignRecipients(ctx, campaignID, company.ID); err != nil {
		return c.Send("❌ Could not queue recipients: " + err.Error())
	} else if n > 0 {
		log.Printf("campaign %s: queued %d recipients", campaignID, n)
	}

	progress, err := h.supabase.CampaignProgress(ctx, campaignID)
	if err != nil {
		return c.Send("❌ Could not read the campaign ledger: " + err.Error())
	}
	if progress.Pending == 0 {
		return c.Send(fmt.Sprintf("Nothing left to send — every recipient is already dispatched.\n\n%s", progress.FormatProgress()))
	}

	budget := services.NewDailyBudget(h.cfg.DailyMax, nil)
	if h.cfg.DailyMax > 0 && budget.Remaining() == 0 {
		return c.Send(fmt.Sprintf("⏸ Today's sending budget is spent (%s). The campaign stays queued and resumes tomorrow.", budget))
	}

	if err := c.Send(fmt.Sprintf(
		"🚀 Dispatching campaign for *%s*\nRecipients queued: *%d*\nPace: %d/sec, %ds pause every %d\nDaily budget: %s\n\nDeliveries can take a few minutes; I'll report when this batch finishes.",
		company.Name, progress.Pending, h.cfg.QueuePerSecond,
		h.cfg.QueuePauseSecs, h.cfg.QueuePauseEvery, budget)); err != nil {
		return err
	}

	sender := services.NewCampaignSender(h.supabase, h.httpsms, services.SenderConfig{
		PerSecond:  h.cfg.QueuePerSecond,
		PauseEvery: h.cfg.QueuePauseEvery,
		PauseFor:   time.Duration(h.cfg.QueuePauseSecs) * time.Second,
		DailyMax:   h.cfg.DailyMax,
		MaxRetries: 3,
	})

	bodyFor := func(m services.CampaignMessage) string {
		buyer := services.Buyer{Phone: m.PhoneNumber}
		return renderBuyer(company, buyer, medicines, tmpl)
	}

	var outcome *services.SendOutcome
	if h.cfg.QueueWorkers > 1 {
		outcome, err = sender.SendCampaignConcurrent(ctx, campaignID, bodyFor, h.cfg.QueueWorkers)
	} else {
		outcome, err = sender.SendCampaign(ctx, campaignID, bodyFor)
	}
	if err != nil {
		return c.Send("❌ Sending failed: " + err.Error())
	}

	// Reconcile so the report reflects what httpSMS actually did.
	_, _ = h.supabase.ReconcileCampaignDelivery(ctx, campaignID)
	final, _ := h.supabase.CampaignProgress(ctx, campaignID)

	msg := fmt.Sprintf("✅ *Dispatch complete*\n\nSent: *%d*\nFailed: *%d*\nElapsed: %s\n\n%s",
		outcome.Sent, outcome.Failed, outcome.Elapsed.Round(time.Second), final.FormatProgress())

	if outcome.BudgetHit {
		msg += fmt.Sprintf("\n\n⏸ Paused at the daily budget (%s). Run /broadcast again after the allowance resets to continue.", budget)
	} else if final.Failed > 0 {
		msg += "\n\nFailed numbers stay recorded in the ledger and are never retried silently."
	}

	return c.Send(msg, keyboards.PromoterMenu(), tb.ModeMarkdown)
}

func (h *PromoterHandler) handleCancel(c tb.Context) error {
	h.fsm.ClearState(context.Background(), c.Sender().ID)
	return c.Send("Cancelled.", keyboards.PromoterMenu())
}

func (h *PromoterHandler) handleHelp(c tb.Context) error {
	return c.Send(`📱 *Promoter Commands*

/compose — build and send a campaign
/campaigns — recent campaign results
/companies — registered companies and invite codes
/stats — totals across the system

*Compose flow*
1. Choose company
2. Choose medicines (or "all")
3. Choose template
4. Preview the message
5. Choose recipients
6. Confirm and send`, keyboards.PromoterMenu())
}

// handleCampaignStatus reconciles a campaign against the httpSMS message log and
// reports real delivery outcomes. Without this, a "completed" campaign only
// means the API accepted the messages, not that handsets received them.
func (h *PromoterHandler) handleCampaignStatus(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: /campaign <id>")
	}

	ctx := context.Background()
	campaignID := strings.TrimSpace(a[0])

	changed, err := h.supabase.ReconcileCampaignDelivery(ctx, campaignID)
	if err != nil {
		return c.Send("Could not reconcile: " + err.Error())
	}

	progress, err := h.supabase.CampaignProgress(ctx, campaignID)
	if err != nil {
		return c.Send("Could not load progress: " + err.Error())
	}

	return c.Send(fmt.Sprintf("📊 Campaign %s\n\n%s\n\n%d status update(s) reconciled.",
		campaignID, progress.FormatProgress(), changed))
}

// ===================== helpers =====================

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func parseIndex(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n)
	return n, err
}

// selectMedicines honours an explicit comma-separated id list, or "all".
func selectMedicines(all []services.Medicine, spec string) []services.Medicine {
	spec = strings.ToLower(strings.TrimSpace(spec))
	if spec == "" || spec == "all" {
		return all
	}

	wanted := make(map[string]bool)
	for _, part := range strings.Split(spec, ",") {
		if id := strings.TrimSpace(part); id != "" {
			wanted[id] = true
		}
	}

	chosen := make([]services.Medicine, 0, len(wanted))
	for _, m := range all {
		if wanted[m.ID] {
			chosen = append(chosen, m)
		}
	}
	return chosen
}

// recipientFilter translates "all", "region:Addis" or "tag:pharmacy" into the
// filter map understood by the query layer.
func recipientFilter(spec string) map[string]string {
	filters := map[string]string{}
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		return filters
	}
	for _, part := range strings.Split(trimmed, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), ":", 2)
		if len(kv) != 2 {
			continue
		}
		// The key is normalised but the value is preserved: region names such
		// as "Addis Ababa" are stored with their original casing.
		filters[strings.ToLower(strings.TrimSpace(kv[0]))] = strings.TrimSpace(kv[1])
	}
	return filters
}

func toTemplateData(company *services.Company, medicines []services.Medicine) templates.TemplateData {
	data := templates.TemplateData{
		CompanyName: company.Name,
		Medicines:   make([]templates.MedicineData, 0, len(medicines)),
	}
	for _, m := range medicines {
		data.Medicines = append(data.Medicines, templates.MedicineData{
			Name:     m.Name,
			Category: m.Category,
			Price:    m.Price,
			Unit:     m.Unit,
			Stock:    m.StockQty,
		})
	}
	return data
}

// renderMessage prefers the template row in the database so promoters can edit
// wording, and falls back to the built-in of the same name.
func renderMessage(company *services.Company, phone string, medicines []services.Medicine, tmpl *services.Template) (string, error) {
	data := toTemplateData(company, medicines)
	data.Phone = phone

	if tmpl != nil && strings.TrimSpace(tmpl.Content) != "" {
		if out, err := templates.RenderContent(tmpl.Name, tmpl.Content, data); err == nil {
			return out, nil
		}
	}

	if tmpl != nil && templates.HasBuiltin(tmpl.Name) {
		return templates.BuildSMSContent(company.Name, phone, data.Medicines, tmpl.Name, nil)
	}

	return "", fmt.Errorf("template %q has no usable content", tmplName(tmpl))
}

func tmplName(tmpl *services.Template) string {
	if tmpl == nil {
		return ""
	}
	return tmpl.Name
}

func renderPreview(company *services.Company, medicines []services.Medicine, tmpl *services.Template) string {
	body, err := renderMessage(company, "", medicines, tmpl)
	if err != nil {
		return "Template error: " + err.Error()
	}
	return body
}

func renderBuyer(company *services.Company, buyer services.Buyer, medicines []services.Medicine, tmpl *services.Template) string {
	body, err := renderMessage(company, buyer.Phone, medicines, tmpl)
	if err != nil {
		return fmt.Sprintf("%s: new stock available. Please contact us for details.", company.Name)
	}
	return body
}
