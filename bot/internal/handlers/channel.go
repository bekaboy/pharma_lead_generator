package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Channel posting: publish approved importer products to one or more
// registered Telegram channels, groups or supergroups.
//
// The body is generated from the product rows so the channel cannot advertise a
// draft or a product whose importer paused promotions. A post to several chats
// shares one batch id in the ledger.

func (h *AdminHandler) handleChannelCommand(c tb.Context) error {
	if !h.cfg.ChannelPostingEnabled {
		return c.Send("📣 Channel posting is off.\n\n" +
			"Add the bot to the channel as an administrator, then set CHANNEL_POSTING_ENABLED=true.")
	}
	return h.renderChannelManager(c)
}

// senderCompany resolves the organisation that owns channel posts:
// SENDER_ORG_ID when set, otherwise the non-wholesaler with the largest contact
// audience.
func (h *AdminHandler) senderCompany(ctx context.Context, workspaceID string) (string, error) {
	if id := strings.TrimSpace(h.cfg.SenderOrgID); id != "" {
		profile, err := h.supabase.LoadCompanyProfile(ctx, workspaceID, id)
		if err != nil {
			return "", fmt.Errorf("SENDER_ORG_ID %s: %w", id, err)
		}
		if !services.ValidSenderOrgType(profile.OrgType) {
			return "", fmt.Errorf("SENDER_ORG_ID %s has org_type %q; channel posts must be owned by the operator or a distributor", id, profile.OrgType)
		}
		return id, nil
	}
	return h.supabase.SenderCompanyID(ctx, workspaceID)
}

func (h *AdminHandler) channelTargets(ctx context.Context, companyID string) ([]services.ChannelTarget, error) {
	return h.supabase.ChannelTargetsForCompany(ctx, companyID, h.cfg.TelegramChannelID)
}

func (h *AdminHandler) channelRegistry(ctx context.Context, companyID string) ([]services.ChannelTarget, error) {
	return h.supabase.ChannelRegistry(ctx, companyID, h.cfg.TelegramChannelID)
}

func channelTargetTitle(t services.ChannelTarget) string {
	if title := strings.TrimSpace(t.Title); title != "" {
		return title
	}
	return fmt.Sprintf("Chat %d", t.ChatID)
}

func channelTargetIcon(chatType string) string {
	switch chatType {
	case services.ChannelChatGroup, services.ChannelChatSuperGroup:
		return "👥"
	default:
		return "📣"
	}
}

func channelTargetLine(t services.ChannelTarget) string {
	line := fmt.Sprintf("%s *%s*", channelTargetIcon(t.ChatType), escapeMD(channelTargetTitle(t)))
	if t.Username != "" {
		line += " (@" + escapeMD(strings.TrimPrefix(t.Username, "@")) + ")"
	}
	line += " — " + services.ChannelChatTypeLabel(t.ChatType)
	if !t.Active {
		line += " · paused"
	}
	return line
}

// renderChannelManager lists every registered destination and the actions that
// operate on the registry. A chat becomes a target when an admin adds the bot.
func (h *AdminHandler) renderChannelManager(c tb.Context) error {
	ctx := context.Background()
	companyID, err := h.senderCompany(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ No sending organisation found. Create an organisation first, or set SENDER_ORG_ID.")
	}
	targets, err := h.channelRegistry(ctx, companyID)
	if err != nil {
		return c.Send("Could not load the channel registry. Please try again.")
	}

	var b strings.Builder
	b.WriteString("📣 *Channel manager*\n\n")
	if len(targets) == 0 {
		b.WriteString("No chats are registered yet.\n\n" +
			"Add this bot as an administrator to a channel, group or supergroup. " +
			"An admin who adds it can register it automatically.")
	} else {
		for _, t := range targets {
			b.WriteString("• " + channelTargetLine(t) + "\n")
		}
		b.WriteString("\nPosts can go to one target or several at once.")
	}

	activeTargets := 0
	for _, t := range targets {
		if t.Active {
			activeTargets++
		}
	}
	if len(targets) > 0 && activeTargets == 0 {
		b.WriteString("\nAll targets are paused. Resume one to publish again.")
	}
	markup := &tb.ReplyMarkup{}
	if activeTargets > 0 {
		inlineRow(markup,
			tb.Btn{Text: "✍️ New post", Data: "chn:new"},
			tb.Btn{Text: "🕘 History", Data: "chn:hist"},
		)
	} else {
		inlineRow(markup, tb.Btn{Text: "🕘 History", Data: "chn:hist"})
	}
	inlineRow(markup, tb.Btn{Text: "♻️ Refresh", Data: "chn:refresh"})
	for i, t := range targets {
		if i >= 8 || t.ID == "" {
			continue
		}
		action := "Pause"
		if !t.Active {
			action = "Resume"
		}
		inlineRow(markup, tb.Btn{
			Text: action + " " + truncateLabel(channelTargetTitle(t)),
			Data: "chn:a:" + strconv.FormatInt(t.ChatID, 10),
		})
	}
	inlineRow(markup, tb.Btn{Text: "✖ Close", Data: "chn:cancel"})

	return c.Send(b.String(), markup, tb.ModeMarkdown)
}

// startChannelComposer begins a multi-target post. Every active target starts
// selected; the operator can remove any of them on the next screen.
func (h *AdminHandler) startChannelComposer(c tb.Context) error {
	if !h.cfg.ChannelPostingEnabled {
		return c.Send("📣 Channel posting is off.")
	}
	ctx := context.Background()
	companyID, err := h.senderCompany(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ No sending organisation found.")
	}
	targets, err := h.channelTargets(ctx, companyID)
	if err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("📣 No channel configured.\n\n" +
				"Add this bot to a channel, group or supergroup as an administrator. " +
				"An admin who adds it registers it automatically.")
		}
		return c.Send("Could not load the channel registry. Please try again.")
	}
	if len(targets) == 0 {
		return c.Send("📣 No active channel targets.\n\n" +
			"Resume a target in /channel or add the bot to a chat as an administrator.")
	}
	ids := make([]string, 0, len(targets))
	for _, t := range targets {
		ids = append(ids, strconv.FormatInt(t.ChatID, 10))
	}
	state := map[string]string{
		"channel_company":    companyID,
		"channel_targets":    strings.Join(ids, ","),
		"channel_importer":   "",
		"channel_medicines":  "",
		"channel_body":       "",
		"channel_template":   "",
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state, 0); err != nil {
		return c.Send("Could not start the channel post. Please try again.")
	}
	return h.renderChannelTargets(c)
}

func (h *AdminHandler) renderChannelTargets(c tb.Context) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	companyID := state.Data["channel_company"]
	if companyID == "" {
		if companyID, err = h.senderCompany(ctx, h.workspaceID(c)); err != nil {
			return c.Send("❌ No sending organisation found.")
		}
		state.Data["channel_company"] = companyID
	}
	targets, err := h.channelTargets(ctx, companyID)
	if err != nil || len(targets) == 0 {
		return c.Send("No active channel targets. Add the bot to a chat as an administrator first.")
	}
	if _, ok := state.Data["channel_targets"]; !ok {
		ids := make([]string, 0, len(targets))
		for _, t := range targets {
			ids = append(ids, strconv.FormatInt(t.ChatID, 10))
		}
		state.Data["channel_targets"] = strings.Join(ids, ",")
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}

	selected := channelSelected(state.Data["channel_targets"])
	selectedCount := 0
	markup := &tb.ReplyMarkup{}
	for _, t := range targets {
		mark := "◻"
		if selected[strconv.FormatInt(t.ChatID, 10)] {
			mark = "✅"
			selectedCount++
		}
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(mark + " " + channelTargetIcon(t.ChatType) + " " + channelTargetTitle(t)),
			Data: "chn:g:" + strconv.FormatInt(t.ChatID, 10),
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "✅ All", Data: "chn:all"},
		tb.Btn{Text: "◻ None", Data: "chn:none"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📄 Template", Data: "chn:template"},
		tb.Btn{Text: "📊 Group", Data: "chn:group"},
		tb.Btn{Text: "📦 Inventory", Data: "chn:inventory"},
	)
	inlineRow(markup,
		tb.Btn{Text: "➡️ Continue", Data: "chn:next"},
		tb.Btn{Text: "↩ Manager", Data: "chn:manage"},
	)
	inlineRow(markup, tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"})

	return c.Send(fmt.Sprintf("📣 *Choose destinations*\n\n%d selected. Tap a chat to toggle it.",
		selectedCount), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) toggleChannelTargetSelection(c tb.Context, rawChatID string) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(rawChatID), 10, 64)
	if err != nil || chatID == 0 {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown chat"})
	}
	state.Data["channel_targets"] = toggleCSV(state.Data["channel_targets"], strconv.FormatInt(chatID, 10))
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.renderChannelTargets(c)
}

func toggleCSV(csv, value string) string {
	seen := false
	out := []string{}
	for _, part := range strings.Split(csv, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == value {
			seen = true
			continue
		}
		out = append(out, part)
	}
	if !seen {
		out = append(out, value)
	}
	return strings.Join(out, ",")
}

func (h *AdminHandler) selectAllChannelTargets(c tb.Context, all bool) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	companyID := state.Data["channel_company"]
	if companyID == "" {
		if companyID, err = h.senderCompany(ctx, h.workspaceID(c)); err != nil {
			return c.Send("❌ No sending organisation found.")
		}
	}
	targets, err := h.channelTargets(ctx, companyID)
	if err != nil {
		return c.Send("Could not load the channel registry. Please try again.")
	}
	ids := make([]string, 0, len(targets))
	if all {
		for _, t := range targets {
			ids = append(ids, strconv.FormatInt(t.ChatID, 10))
		}
	}
	state.Data["channel_targets"] = strings.Join(ids, ",")
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.renderChannelTargets(c)
}

func (h *AdminHandler) renderChannelImporters(c tb.Context) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	targets, err := h.selectedChannelTargets(ctx, h.workspaceID(c), state)
	if err != nil || len(targets) == 0 {
		return c.Send("Pick at least one destination first.")
	}

	promoters, err := h.supabase.ListPromoters(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("Could not load importers. Please try again.")
	}
	if len(promoters) == 0 {
		return c.Send("📣 *No products to post yet.*\n\n"+
			"An importer needs an approved product before it can appear in a channel.",
			tb.ModeMarkdown)
	}

	markup := &tb.ReplyMarkup{}
	for _, p := range promoters {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(fmt.Sprintf("%s (%d)", p.Name, p.Approved)),
			Data: "chn:i:" + p.CompanyID,
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Destinations", Data: "chn:tgts"},
		tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"},
	)
	return c.Send(fmt.Sprintf("📣 *Destinations:* %d\n\nPick the importer whose products to post.",
		len(targets)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) renderChannelProducts(c tb.Context, importerID string) error {
	ctx := context.Background()

	// Check for grouping and inventory filters in state
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}

	// Switching importer starts a fresh selection
	if state.Data["channel_importer"] != importerID {
		state.Data["channel_importer"] = importerID
		state.Data["channel_medicines"] = ""
	}
	if state.Data["channel_body"] != "" {
		state.Data["channel_body"] = ""
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}

	// Get grouping and inventory config from state
	grouping := h.getGroupingFromState(state.Data)
	inventory := h.getInventoryFromState(state.Data)

	// Fetch offers with grouping if configured
	var offers []services.Offer
	if grouping != nil && grouping.ByField != "" {
		result, err := h.supabase.ListApprovedOffersGrouped(ctx, h.workspaceID(c), importerID, 50, *grouping, *inventory)
		if err != nil {
			return c.Send("Could not load products: " + err.Error())
		}
		// Flatten grouped offers for selection UI
		for _, grp := range result.Groups {
			offers = append(offers, grp.Offers...)
		}
	} else {
		offers, err = h.supabase.ListApprovedOffersFiltered(ctx, h.workspaceID(c), importerID, 50, *inventory)
		if err != nil {
			return c.Send("Could not load products: " + err.Error())
		}
	}
	if len(offers) == 0 {
		return c.Send("That importer has no approved products matching your filters.")
	}

	selected := channelSelected(state.Data["channel_medicines"])
	markup := &tb.ReplyMarkup{}
	for _, o := range offers {
		mark := "◻"
		if selected[o.MedicineID] {
			mark = "✅"
		}
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(mark + " " + o.Name),
			Data: "chn:t:" + o.MedicineID,
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "Preview ▶", Data: "chn:done"},
		tb.Btn{Text: "↩ Importers", Data: "chn:list"},
	)
	inlineRow(markup, tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"})

	// Show grouping/inventory status
	statusParts := []string{}
	if grouping != nil && grouping.ByField != "" {
		statusParts = append(statusParts, fmt.Sprintf("📊 Grouped by %s", grouping.ByField))
	}
	if inventory != nil && (inventory.HideOutOfStock || inventory.ShowExpiryAlert) {
		statusParts = append(statusParts, "📦 Inventory filter active")
	}
	statusMsg := ""
	if len(statusParts) > 0 {
		statusMsg = "\n\n" + strings.Join(statusParts, " · ")
	}

	return c.Send(fmt.Sprintf("📦 *%s*%s\n\nTap products to include them (%d selected).",
		escapeMD(offers[0].CompanyName), statusMsg, len(selected)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) toggleChannelProduct(c tb.Context, medicineID string) error {
	ctx := context.Background()

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	if state.Data["channel_importer"] == "" {
		return c.Send("Pick an importer first.")
	}

	selected := channelSelected(state.Data["channel_medicines"])
	if selected[medicineID] {
		delete(selected, medicineID)
	} else {
		selected[medicineID] = true
	}
	ids := make([]string, 0, len(selected))
	for id := range selected {
		ids = append(ids, id)
	}
	state.Data["channel_medicines"] = strings.Join(ids, ",")
	state.Data["channel_body"] = ""
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save your selection. Please try again.")
	}

	return h.renderChannelProducts(c, state.Data["channel_importer"])
}

func (h *AdminHandler) channelChosenOffers(ctx context.Context, workspaceID, importerID string, selected map[string]bool) ([]services.Offer, error) {
	offers, err := h.supabase.ListApprovedOffers(ctx, workspaceID, importerID, 20)
	if err != nil {
		return nil, err
	}
	var chosen []services.Offer
	for _, o := range offers {
		if selected[o.MedicineID] {
			chosen = append(chosen, o)
		}
	}
	if len(chosen) == 0 {
		return nil, fmt.Errorf("those products are no longer approved")
	}
	if len(chosen) != len(selected) {
		return nil, fmt.Errorf("one or more products are no longer approved")
	}
	return chosen, nil
}

func (h *AdminHandler) selectedChannelTargets(ctx context.Context, workspaceID string, state *services.FSMState) ([]services.ChannelTarget, error) {
	companyID := state.Data["channel_company"]
	if companyID == "" {
		var err error
		if companyID, err = h.senderCompany(ctx, workspaceID); err != nil {
			return nil, err
		}
	}
	registry, err := h.channelRegistry(ctx, companyID)
	if err != nil {
		return nil, err
	}
	selected, hasSelection := state.Data["channel_targets"]
	selectedIDs := channelSelected(selected)
	var out []services.ChannelTarget
	for _, t := range registry {
		if !t.Active {
			continue
		}
		if hasSelection {
			if !selectedIDs[strconv.FormatInt(t.ChatID, 10)] {
				continue
			}
		}
		out = append(out, t)
	}
	if len(out) == 0 && !hasSelection {
		if raw := state.Data["channel_chat"]; raw != "" {
			if chatID, err := strconv.ParseInt(raw, 10, 64); err == nil && chatID != 0 {
				out = append(out, services.ChannelTarget{
					CompanyID: companyID, ChatID: chatID,
					Title: state.Data["channel_title"], ChatType: services.ChannelChatChannel, Active: true,
				})
			}
		}
	}
	return out, nil
}

func (h *AdminHandler) buildChannelCard(ctx context.Context, workspaceID, importerID string, offers []services.Offer, templateID string, grouping *services.ChannelGroupingConfig, inventory *services.ChannelInventoryFilter) (services.ChannelCard, error) {
	// Get template if specified
	var tmpl *services.ChannelTemplate
	if templateID != "" {
		t, err := h.supabase.GetChannelTemplate(ctx, workspaceID, templateID)
		if err == nil && t != nil {
			tmpl = t
		}
	}

	// Render body using template or default
	var body string
	if tmpl != nil {
		body = h.renderChannelBodyWithTemplate(offers, tmpl.Config, grouping, inventory)
	} else {
		body = renderChannelBody(offers)
	}

	profile, err := h.supabase.LoadCompanyProfile(ctx, workspaceID, importerID)
	if err != nil {
		profile = nil
	}
	if contact := renderChannelContact(profile); contact != "" {
		body += "\n\n" + contact
	}

	// Add template disclaimer if present
	if tmpl != nil && strings.TrimSpace(tmpl.Config.Disclaimer) != "" {
		body += "\n\n" + tmpl.Config.Disclaimer
	}

	card := services.ChannelCard{Text: body, Caption: body}

	ids := make([]string, 0, len(offers))
	for _, o := range offers {
		ids = append(ids, o.MedicineID)
	}
	if h.r2 != nil {
		if key, err := h.supabase.TelegramProductImageKey(ctx, importerID, ids); err == nil && key != "" {
			card.PhotoURL = h.r2.PublicURL(key)
		}
	}

	// Add CTA button from template or default
	if tmpl != nil && tmpl.Config.CTAButton != nil && strings.TrimSpace(tmpl.Config.CTAButton.Text) != "" {
		btn := tmpl.Config.CTAButton
		url := btn.URL
		if url == "" && profile != nil && strings.TrimSpace(profile.Website) != "" {
			url = strings.TrimSpace(profile.Website)
		}
		if url != "" {
			if !strings.Contains(url, "://") {
				url = "https://" + url
			}
			card.Buttons = []services.ChannelURLButton{{Text: btn.Text, URL: url}}
		}
	} else if profile != nil && strings.TrimSpace(profile.Website) != "" {
		link := strings.TrimSpace(profile.Website)
		if !strings.Contains(link, "://") {
			link = "https://" + link
		}
		card.Buttons = []services.ChannelURLButton{{Text: "🌐 Visit supplier", URL: link}}
	}

	return card, nil
}

func (h *AdminHandler) previewChannelPost(c tb.Context) error {
	ctx := context.Background()

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	importerID := state.Data["channel_importer"]
	selected := channelSelected(state.Data["channel_medicines"])
	if importerID == "" || len(selected) == 0 {
		return c.Send("Pick at least one product first.")
	}

	chosen, err := h.channelChosenOffers(ctx, h.workspaceID(c), importerID, selected)
	if err != nil {
		return c.Send("Could not load the products: " + err.Error())
	}
	targets, err := h.selectedChannelTargets(ctx, h.workspaceID(c), state)
	if err != nil || len(targets) == 0 {
		return c.Send("Pick at least one destination first.")
	}

	// Get template, grouping, inventory from state
	templateID := state.Data["channel_template"]
	grouping := h.getGroupingFromState(state.Data)
	inventory := h.getInventoryFromState(state.Data)

	card, err := h.buildChannelCard(ctx, h.workspaceID(c), importerID, chosen, templateID, grouping, inventory)
	if err != nil {
		return c.Send("Could not build the preview: " + err.Error())
	}
	state.Data["channel_body"] = card.Text
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Send("Could not save the preview. Please try again.")
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📣 Post now", Data: "chn:post"},
		tb.Btn{Text: "✏️ Change products", Data: "chn:back"},
	)
	inlineRow(markup,
		tb.Btn{Text: "↩ Destinations", Data: "chn:tgts"},
		tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"},
	)

	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, channelTargetTitle(t))
	}
	return c.Send(fmt.Sprintf("*Preview* — %s\n\nTo: %s\n\n%s",
		escapeMD(channelTargetTitle(targets[0])), escapeMD(strings.Join(names, ", ")), card.Text),
		markup, tb.ModeMarkdown)
}

func (h *AdminHandler) postChannelPost(c tb.Context) error {
	ctx := context.Background()

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	importerID := state.Data["channel_importer"]
	selected := channelSelected(state.Data["channel_medicines"])
	if importerID == "" || len(selected) == 0 {
		return c.Send("There is nothing to post. Start again with /channel.")
	}
	chosen, err := h.channelChosenOffers(ctx, h.workspaceID(c), importerID, selected)
	if err != nil {
		return c.Send("❌ " + err.Error() + ". Nothing was sent.")
	}
	targets, err := h.selectedChannelTargets(ctx, h.workspaceID(c), state)
	if err != nil || len(targets) == 0 {
		return c.Send("Pick at least one destination first.")
	}

	// Get template, grouping, inventory from state
	templateID := state.Data["channel_template"]
	grouping := h.getGroupingFromState(state.Data)
	inventory := h.getInventoryFromState(state.Data)

	card, err := h.buildChannelCard(ctx, h.workspaceID(c), importerID, chosen, templateID, grouping, inventory)
	if err != nil {
		return c.Send("Could not build the post: " + err.Error())
	}

	ids := make([]string, 0, len(selected))
	for id := range selected {
		ids = append(ids, id)
	}
	batchID, err := services.NewChannelBatchID()
	if err != nil {
		return c.Send("Could not create a post batch: " + err.Error())
	}

	poster := services.NewChannelPoster(h.supabase, h.telegram)
	var (
		posted  []string
		failed  []string
		records []string
	)
	for _, target := range targets {
		messageID, postID, err := poster.PostCard(ctx, target, ids, card, batchID, c.Sender().ID)
		if err != nil {
			if messageID != 0 {
				posted = append(posted, fmt.Sprintf("%s (message %d)", channelTargetTitle(target), messageID))
				records = append(records, fmt.Sprintf("%s: posted but not recorded: %v", channelTargetTitle(target), err))
			} else {
				failed = append(failed, fmt.Sprintf("%s: %v", channelTargetTitle(target), err))
			}
			continue
		}
		posted = append(posted, fmt.Sprintf("%s (message %d, record %s)", channelTargetTitle(target), messageID, postID))
	}

	_ = h.fsm.ClearState(ctx, c.Sender().ID)

	if len(posted) == 0 {
		return c.Send("❌ Could not post to any destination.\n\n" + strings.Join(failed, "\n"))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "✅ Posted to %d of %d destination(s).\n\n", len(posted), len(targets))
	b.WriteString(strings.Join(posted, "\n"))
	if len(failed) > 0 {
		b.WriteString("\n\nFailed:\n" + strings.Join(failed, "\n"))
	}
	if len(records) > 0 {
		b.WriteString("\n\n" + strings.Join(records, "\n"))
	}
	b.WriteString("\n\nBatch: " + batchID)
	return c.Send(b.String())
}

func (h *AdminHandler) renderChannelHistory(c tb.Context, offset int) error {
	ctx := context.Background()
	companyID, err := h.senderCompany(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ No sending organisation found.")
	}
	if offset < 0 {
		offset = 0
	}
	const pageSize = 10
	posts, err := h.supabase.ListChannelPosts(ctx, companyID, pageSize, offset)
	if err != nil {
		return c.Send("Could not load channel history. Please try again.")
	}

	var b strings.Builder
	b.WriteString("🕘 *Channel history*\n\n")
	if len(posts) == 0 {
		if offset == 0 {
			b.WriteString("No posts have been published yet.")
		} else {
			b.WriteString("No more posts.")
		}
	} else {
		for _, p := range posts {
			line := fmt.Sprintf("• %s · %s %s · %d product(s)",
				p.PostedAt.Format("02 Jan 15:04"), channelTargetIcon(p.ChatType),
				escapeMD(titleOr(p.ChannelTitle)), len(p.MedicineIDs))
			if p.BatchID != "" {
				line += " · batch " + services.ShortID(p.BatchID)
			}
			if snippet := channelPostSnippet(p.Body); snippet != "" {
				line += "\n  " + escapeMD(snippet)
			}
			b.WriteString(line + "\n")
		}
	}

	markup := &tb.ReplyMarkup{}
	if len(posts) == pageSize {
		inlineRow(markup, tb.Btn{
			Text: "Older ▶", Data: fmt.Sprintf("chn:hp:%d", offset+pageSize),
		})
	}
	if offset > 0 {
		prev := offset - pageSize
		if prev < 0 {
			prev = 0
		}
		inlineRow(markup, tb.Btn{Text: "◀ Newer", Data: fmt.Sprintf("chn:hp:%d", prev)})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Manager", Data: "chn:manage"},
		tb.Btn{Text: "✖ Close", Data: "chn:cancel"},
	)
	return c.Send(b.String(), markup, tb.ModeMarkdown)
}

func channelPostSnippet(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	line := strings.SplitN(body, "\n", 2)[0]
	return truncateLabel(line)
}

func (h *AdminHandler) toggleChannelTarget(c tb.Context, rawChatID string) error {
	ctx := context.Background()
	chatID, err := strconv.ParseInt(strings.TrimSpace(rawChatID), 10, 64)
	if err != nil || chatID == 0 {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown chat"})
	}
	companyID, err := h.senderCompany(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ No sending organisation found.")
	}
	targets, err := h.channelRegistry(ctx, companyID)
	if err != nil {
		return c.Send("Could not load the channel registry. Please try again.")
	}
	var found *services.ChannelTarget
	for i := range targets {
		if targets[i].ChatID == chatID {
			found = &targets[i]
			break
		}
	}
	if found == nil || found.ID == "" {
		return c.Respond(&tb.CallbackResponse{
			Text:      "This target comes from TELEGRAM_CHANNEL_ID; change the environment to pause it.",
			ShowAlert: true,
		})
	}
	if err := h.supabase.SetChannelActive(ctx, companyID, chatID, !found.Active); err != nil {
		return c.Send("Could not update the target: " + err.Error())
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.renderChannelManager(c)
}

func (h *AdminHandler) cancelChannelPost(c tb.Context) error {
	_ = h.fsm.ClearState(context.Background(), c.Sender().ID)
	return c.Send("Channel post cancelled.", dashboardMarkup(false, false))
}

// handleChannelCallback routes the chn: namespace.
func (h *AdminHandler) handleChannelCallback(c tb.Context, data string) error {
	switch {
	case data == "chn:manage", data == "chn:refresh":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelManager(c)
	case data == "chn:new":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startChannelComposer(c)
	case data == "chn:template":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderTemplateSelection(c)
	case data == "chn:tgts":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelTargets(c)
	case data == "chn:next":
		ctx := context.Background()
		state, _ := h.fsm.GetState(ctx, c.Sender().ID)
		if state == nil || state.State != fsm.StateChannelPost {
			return c.Respond(&tb.CallbackResponse{Text: "Start again with /channel", ShowAlert: true})
		}
		selected, has := state.Data["channel_targets"]
		if has && len(channelSelected(selected)) == 0 {
			return c.Respond(&tb.CallbackResponse{Text: "Pick at least one destination", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelImporters(c)
	case data == "chn:all":
		return h.selectAllChannelTargets(c, true)
	case data == "chn:none":
		return h.selectAllChannelTargets(c, false)
	case data == "chn:list":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelImporters(c)
	case data == "chn:group":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderGroupingSelection(c)
	case data == "chn:inventory":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderInventorySelection(c)
	case data == "chn:hist":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelHistory(c, 0)
	case data == "chn:cancel":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.cancelChannelPost(c)
	case data == "chn:done":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.previewChannelPost(c)
	case data == "chn:back":
		ctx := context.Background()
		state, _ := h.fsm.GetState(ctx, c.Sender().ID)
		if state == nil || state.Data["channel_importer"] == "" {
			return h.renderChannelTargets(c)
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelProducts(c, state.Data["channel_importer"])
	case data == "chn:post":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.postChannelPost(c)
	case strings.HasPrefix(data, "chn:hp:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(data, "chn:hp:"), 0)
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelHistory(c, offset)
	case strings.HasPrefix(data, "chn:a:"):
		return h.toggleChannelTarget(c, strings.TrimPrefix(data, "chn:a:"))
	case strings.HasPrefix(data, "chn:g:"):
		return h.toggleChannelTargetSelection(c, strings.TrimPrefix(data, "chn:g:"))
	case strings.HasPrefix(data, "chn:i:"):
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderChannelProducts(c, strings.TrimPrefix(data, "chn:i:"))
	case strings.HasPrefix(data, "chn:t:"):
		return h.toggleChannelProduct(c, strings.TrimPrefix(data, "chn:t:"))
	case strings.HasPrefix(data, "chn:tmpl:"):
		return h.selectTemplate(c, strings.TrimPrefix(data, "chn:tmpl:"))
	case strings.HasPrefix(data, "chn:grp:"):
		return h.selectGrouping(c, strings.TrimPrefix(data, "chn:grp:"))
	case strings.HasPrefix(data, "chn:inv:"):
		return h.selectInventory(c, strings.TrimPrefix(data, "chn:inv:"))
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func channelSelected(csv string) map[string]bool {
	out := map[string]bool{}
	for _, id := range strings.Split(csv, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	return out
}

func renderChannelBody(offers []services.Offer) string {
	company := offers[0].CompanyName
	var b strings.Builder
	fmt.Fprintf(&b, "🏷 *Pharmacy offers* — %s\n\n", escapeMD(company))
	for _, o := range offers {
		fmt.Fprintf(&b, "• *%s*", escapeMD(o.Name))
		if o.Price > 0 {
			fmt.Fprintf(&b, " — %.2f ETB", o.Price)
		}
		if o.BulkPrice > 0 {
			fmt.Fprintf(&b, " (bulk %.2f)", o.BulkPrice)
		}
		if o.UnitsPerBox > 0 {
			fmt.Fprintf(&b, " · %d/box", o.UnitsPerBox)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nOrder through your supplier.")
	return b.String()
}

// renderChannelBodyWithTemplate renders the channel body using a template config.
func (h *AdminHandler) renderChannelBodyWithTemplate(offers []services.Offer, config services.ChannelTemplateConfig, grouping *services.ChannelGroupingConfig, inventory *services.ChannelInventoryFilter) string {
	var b strings.Builder

	// Header
	if strings.TrimSpace(config.Header) != "" {
		// Use first offer's company for header vars
		company := ""
		if len(offers) > 0 {
			company = offers[0].CompanyName
		}
		header := strings.ReplaceAll(config.Header, "{{CompanyName}}", escapeMD(company))
		header = strings.ReplaceAll(header, "{{Category}}", "Products")
		b.WriteString(header + "\n\n")
	}

	// Handle grouping
	if grouping != nil && grouping.ByField != "" {
		// Group offers by the specified field
		groups := h.groupOffers(offers, grouping.ByField, grouping.SortBy, grouping.MaxPerGroup)
		for _, grp := range groups {
			if grouping.ShowHeaders && strings.TrimSpace(grouping.HeaderFmt) != "" {
				groupLabel := strings.ReplaceAll(grouping.HeaderFmt, "{{"+grouping.ByField+"}}", grp.GroupKey)
				b.WriteString(fmt.Sprintf("\n📂 *%s*\n", escapeMD(groupLabel)))
			}
			for _, o := range grp.Offers {
				b.WriteString(h.renderOfferLine(o, config, inventory))
			}
		}
	} else {
		for _, o := range offers {
			b.WriteString(h.renderOfferLine(o, config, inventory))
		}
	}

	// Footer
	if strings.TrimSpace(config.Footer) != "" && len(offers) > 0 {
		o := offers[0]
		footer := config.Footer
		footer = strings.ReplaceAll(footer, "{{UnitsPerBox}}", fmt.Sprintf("%d", o.UnitsPerBox))
		footer = strings.ReplaceAll(footer, "{{BoxesPerCarton}}", fmt.Sprintf("%d", o.BoxesPerCarton))
		footer = strings.ReplaceAll(footer, "{{CompanyPhone}}", "")
		b.WriteString("\n" + footer + "\n")
	}

	b.WriteString("\nOrder through your supplier.")
	return b.String()
}

// renderOfferLine renders a single offer line using the template's item format.
func (h *AdminHandler) renderOfferLine(o services.Offer, config services.ChannelTemplateConfig, inventory *services.ChannelInventoryFilter) string {
	item := config.Item

	// Basic replacements
	item = strings.ReplaceAll(item, "{{Name}}", escapeMD(o.Name))
	item = strings.ReplaceAll(item, "{{GenericName}}", escapeMD(o.GenericName))
	item = strings.ReplaceAll(item, "{{Strength}}", escapeMD(o.Strength))
	item = strings.ReplaceAll(item, "{{DosageForm}}", escapeMD("")) // Not in Offer, would need to fetch
	item = strings.ReplaceAll(item, "{{Brand}}", escapeMD(o.Brand))
	item = strings.ReplaceAll(item, "{{Price}}", fmt.Sprintf("%.2f", o.Price))
	item = strings.ReplaceAll(item, "{{BulkPrice}}", fmt.Sprintf("%.2f", o.BulkPrice))
	item = strings.ReplaceAll(item, "{{UnitsPerBox}}", fmt.Sprintf("%d", o.UnitsPerBox))
	item = strings.ReplaceAll(item, "{{BoxesPerCarton}}", fmt.Sprintf("%d", o.BoxesPerCarton))

	// Conditional fields
	if config.ShowRxBadge {
		item = strings.ReplaceAll(item, "{{#if RxBadge}} 🔴 Rx{{/if}}", " 🔴 Rx")
	} else {
		item = strings.ReplaceAll(item, "{{#if RxBadge}} 🔴 Rx{{/if}}", "")
	}

	if config.ShowBulkPrice && o.BulkPrice > 0 {
		item = strings.ReplaceAll(item, "{{#if BulkPrice}} (Bulk {{BulkPrice}} ETB){{/if}}", fmt.Sprintf(" (Bulk %.2f ETB)", o.BulkPrice))
	} else {
		item = strings.ReplaceAll(item, "{{#if BulkPrice}} (Bulk {{BulkPrice}} ETB){{/if}}", "")
	}

	// Inventory badges (would need stock data from Offer extension)
	// For now, skip as Offer doesn't have stock info

	return "• " + item + "\n"
}

// groupOffers groups offers by a field.
func (h *AdminHandler) groupOffers(offers []services.Offer, byField, sortBy string, maxPerGroup int) []services.OfferGroup {
	groups := make(map[string]*services.OfferGroup)

	for _, o := range offers {
		key := ""
		switch byField {
		case "category":
			key = o.ProductType
		case "manufacturer":
			key = "" // Not in Offer
		case "dosage_form":
			key = "" // Not in Offer
		case "rx_required":
			key = "" // Not in Offer
		case "product_type":
			key = o.ProductType
		default:
			key = o.ProductType
		}
		if key == "" {
			key = "Uncategorized"
		}

		grp, ok := groups[key]
		if !ok {
			grp = &services.OfferGroup{GroupKey: key, GroupLabel: key}
			groups[key] = grp
		}

		if maxPerGroup > 0 && len(grp.Offers) >= maxPerGroup {
			continue
		}
		grp.Offers = append(grp.Offers, o)
	}

	// Convert to slice
	result := make([]services.OfferGroup, 0, len(groups))
	for _, grp := range groups {
		// Sort within group
		sort.Slice(grp.Offers, func(i, j int) bool {
			return grp.Offers[i].Name < grp.Offers[j].Name
		})
		result = append(result, *grp)
	}

	// Sort groups by label
	sort.Slice(result, func(i, j int) bool {
		return result[i].GroupLabel < result[j].GroupLabel
	})

	return result
}

func renderChannelContact(profile *services.CompanyProfile) string {
	if profile == nil {
		return ""
	}
	var parts []string
	if v := strings.TrimSpace(profile.Location); v != "" {
		parts = append(parts, "📍 "+escapeMD(v))
	}
	if v := strings.TrimSpace(profile.Phone); v != "" {
		parts = append(parts, "📞 "+escapeMD(v))
	}
	if v := strings.TrimSpace(profile.Website); v != "" {
		parts = append(parts, "🌐 "+escapeMD(v))
	}
	return strings.Join(parts, "\n")
}

func titleOr(title string) string {
	if strings.TrimSpace(title) == "" {
		return "the channel"
	}
	return title
}

// getGroupingFromState extracts grouping config from FSM state data.
func (h *AdminHandler) getGroupingFromState(data map[string]string) *services.ChannelGroupingConfig {
	if data == nil {
		return nil
	}
	byField := strings.TrimSpace(data["channel_group_by"])
	if byField == "" {
		return nil
	}
	sortBy := strings.TrimSpace(data["channel_group_sort"])
	if sortBy == "" {
		sortBy = "name"
	}
	maxPerGroup := 0
	if s := strings.TrimSpace(data["channel_group_max"]); s != "" {
		fmt.Sscanf(s, "%d", &maxPerGroup)
	}
	showHeaders := true
	if s := strings.TrimSpace(data["channel_group_headers"]); s == "false" {
		showHeaders = false
	}
	headerFmt := strings.TrimSpace(data["channel_group_header_fmt"])
	if headerFmt == "" {
		headerFmt = "📂 {{" + byField + "}}"
	}
	return &services.ChannelGroupingConfig{
		ByField:     byField,
		SortBy:      sortBy,
		MaxPerGroup: maxPerGroup,
		ShowHeaders: showHeaders,
		HeaderFmt:   headerFmt,
	}
}

// getInventoryFromState extracts inventory filter from FSM state data.
func (h *AdminHandler) getInventoryFromState(data map[string]string) *services.ChannelInventoryFilter {
	if data == nil {
		return &services.ChannelInventoryFilter{}
	}
	inv := &services.ChannelInventoryFilter{}
	if s := strings.TrimSpace(data["channel_inv_min_stock"]); s != "" {
		fmt.Sscanf(s, "%d", &inv.MinStock)
	}
	if s := strings.TrimSpace(data["channel_inv_show_stock"]); s == "true" {
		inv.ShowStockLevel = true
	}
	if s := strings.TrimSpace(data["channel_inv_hide_oos"]); s == "true" {
		inv.HideOutOfStock = true
	}
	if s := strings.TrimSpace(data["channel_inv_expiry_alert"]); s == "true" {
		inv.ShowExpiryAlert = true
	}
	if s := strings.TrimSpace(data["channel_inv_expiry_days"]); s != "" {
		fmt.Sscanf(s, "%d", &inv.ExpiryWarningDays)
	}
	return inv
}

// saveGroupingToState saves grouping config to FSM state data.
func (h *AdminHandler) saveGroupingToState(data map[string]string, g *services.ChannelGroupingConfig) {
	if g == nil || g.ByField == "" {
		data["channel_group_by"] = ""
		data["channel_group_sort"] = ""
		data["channel_group_max"] = ""
		data["channel_group_headers"] = ""
		data["channel_group_header_fmt"] = ""
		return
	}
	data["channel_group_by"] = g.ByField
	data["channel_group_sort"] = g.SortBy
	data["channel_group_max"] = fmt.Sprintf("%d", g.MaxPerGroup)
	data["channel_group_headers"] = fmt.Sprintf("%v", g.ShowHeaders)
	data["channel_group_header_fmt"] = g.HeaderFmt
}

// saveInventoryToState saves inventory filter to FSM state data.
func (h *AdminHandler) saveInventoryToState(data map[string]string, inv *services.ChannelInventoryFilter) {
	if inv == nil {
		data["channel_inv_min_stock"] = ""
		data["channel_inv_show_stock"] = ""
		data["channel_inv_hide_oos"] = ""
		data["channel_inv_expiry_alert"] = ""
		data["channel_inv_expiry_days"] = ""
		return
	}
	data["channel_inv_min_stock"] = fmt.Sprintf("%d", inv.MinStock)
	data["channel_inv_show_stock"] = fmt.Sprintf("%v", inv.ShowStockLevel)
	data["channel_inv_hide_oos"] = fmt.Sprintf("%v", inv.HideOutOfStock)
	data["channel_inv_expiry_alert"] = fmt.Sprintf("%v", inv.ShowExpiryAlert)
	data["channel_inv_expiry_days"] = fmt.Sprintf("%d", inv.ExpiryWarningDays)
}

// ===================== New Handler Methods =====================

// renderTemplateSelection shows available channel templates.
func (h *AdminHandler) renderTemplateSelection(c tb.Context) error {
	ctx := context.Background()
	ws := h.workspaceID(c)
	if ws == "" {
		return c.Send("⛔️ No workspace resolved.")
	}

	templates, err := h.supabase.ListChannelTemplates(ctx, ws)
	if err != nil {
		return c.Send("Could not load templates: " + err.Error())
	}

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	current := state.Data["channel_template"]

	markup := &tb.ReplyMarkup{}
	for _, t := range templates {
		mark := "◻"
		if t.ID == current {
			mark = "✅"
		}
		label := truncateLabel(fmt.Sprintf("%s %s", mark, t.Name))
		if t.IsDefault {
			label += " ⭐"
		}
		inlineRow(markup, tb.Btn{
			Text: label,
			Data: "chn:tmpl:" + t.ID,
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "◻ None", Data: "chn:tmpl:"},
		tb.Btn{Text: "➕ Create", Data: "chn:tmpl:new"},
	)
	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "chn:tgts"},
		tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"},
	)
	return c.Send("📄 *Select a template*\n\nThis controls the post layout, fields shown, and disclaimer.", markup, tb.ModeMarkdown)
}

// selectTemplate handles template selection callback.
func (h *AdminHandler) selectTemplate(c tb.Context, templateID string) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Respond(&tb.CallbackResponse{Text: "Session expired", ShowAlert: true})
	}
	if templateID == "" {
		state.Data["channel_template"] = ""
	} else {
		// Verify template exists
		ws := h.workspaceID(c)
		if ws == "" {
			return c.Respond(&tb.CallbackResponse{Text: "No workspace", ShowAlert: true})
		}
		t, err := h.supabase.GetChannelTemplate(ctx, ws, templateID)
		if err != nil || t == nil {
			return c.Respond(&tb.CallbackResponse{Text: "Template not found", ShowAlert: true})
		}
		state.Data["channel_template"] = templateID
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Failed to save", ShowAlert: true})
	}
	return c.Respond(&tb.CallbackResponse{})
}

// renderGroupingSelection shows grouping options.
func (h *AdminHandler) renderGroupingSelection(c tb.Context) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	current := h.getGroupingFromState(state.Data)

	options := []struct {
		Field string
		Label string
	}{
		{"", "◻ No grouping"},
		{"category", "📂 Category"},
		{"manufacturer", "🏭 Manufacturer"},
		{"dosage_form", "💊 Dosage Form"},
		{"rx_required", "🔴 Rx / OTC"},
		{"product_type", "🏷 Product Type"},
	}

	markup := &tb.ReplyMarkup{}
	for _, opt := range options {
		mark := "◻"
		if current != nil && current.ByField == opt.Field {
			mark = "✅"
		}
		label := fmt.Sprintf("%s %s", mark, opt.Label)
		data := "chn:grp:"
		if opt.Field != "" {
			data += opt.Field
		}
		inlineRow(markup, tb.Btn{Text: truncateLabel(label), Data: data})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "chn:tgts"},
		tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"},
	)
	return c.Send("📊 *Group products by*\n\nProducts will be grouped and sections shown with headers.", markup, tb.ModeMarkdown)
}

// selectGrouping handles grouping selection callback.
func (h *AdminHandler) selectGrouping(c tb.Context, field string) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Respond(&tb.CallbackResponse{Text: "Session expired", ShowAlert: true})
	}
	var g *services.ChannelGroupingConfig
	if field != "" {
		g = &services.ChannelGroupingConfig{
			ByField:     field,
			SortBy:      "name",
			MaxPerGroup: 10,
			ShowHeaders: true,
			HeaderFmt:   "📂 {{" + field + "}}",
		}
	}
	h.saveGroupingToState(state.Data, g)
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Failed to save", ShowAlert: true})
	}
	return c.Respond(&tb.CallbackResponse{})
}

// renderInventorySelection shows inventory filter options.
func (h *AdminHandler) renderInventorySelection(c tb.Context) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	current := h.getInventoryFromState(state.Data)

	markup := &tb.ReplyMarkup{}

	// Min stock
	minStock := 0
	if current != nil {
		minStock = current.MinStock
	}
	inlineRow(markup, tb.Btn{
		Text: fmt.Sprintf("📦 Min stock: %d", minStock),
		Data: "chn:inv:min_stock",
	})

	// Toggle options
	toggles := []struct {
		Key   string
		Label string
		On    bool
	}{
		{"show_stock", "📊 Show stock level", false},
		{"hide_oos", "❌ Hide out of stock", false},
		{"expiry_alert", "⚠️ Expiry alert", false},
	}
	if current != nil {
		toggles[0].On = current.ShowStockLevel
		toggles[1].On = current.HideOutOfStock
		toggles[2].On = current.ShowExpiryAlert
	}

	for _, t := range toggles {
		mark := "◻"
		if t.On {
			mark = "✅"
		}
		inlineRow(markup, tb.Btn{
			Text: fmt.Sprintf("%s %s", mark, t.Label),
			Data: "chn:inv:" + t.Key,
		})
	}

	// Expiry days
	expiryDays := 60
	if current != nil && current.ExpiryWarningDays > 0 {
		expiryDays = current.ExpiryWarningDays
	}
	inlineRow(markup, tb.Btn{
		Text: fmt.Sprintf("📅 Expiry warning: %d days", expiryDays),
		Data: "chn:inv:expiry_days",
	})

	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "chn:tgts"},
		tb.Btn{Text: "✖ Cancel", Data: "chn:cancel"},
	)
	return c.Send("📦 *Inventory filters*\n\nOnly products matching these filters will be shown for selection.", markup, tb.ModeMarkdown)
}

// selectInventory handles inventory filter toggle callbacks.
func (h *AdminHandler) selectInventory(c tb.Context, key string) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Respond(&tb.CallbackResponse{Text: "Session expired", ShowAlert: true})
	}
	current := h.getInventoryFromState(state.Data)

	switch key {
	case "min_stock":
		// Cycle: 0 -> 1 -> 5 -> 10 -> 0
		next := []int{0, 1, 5, 10}
		idx := 0
		for i, v := range next {
			if v == current.MinStock {
				idx = (i + 1) % len(next)
				break
			}
		}
		current.MinStock = next[idx]
	case "show_stock":
		current.ShowStockLevel = !current.ShowStockLevel
	case "hide_oos":
		current.HideOutOfStock = !current.HideOutOfStock
	case "expiry_alert":
		current.ShowExpiryAlert = !current.ShowExpiryAlert
	case "expiry_days":
		// Cycle: 30 -> 60 -> 90 -> 120 -> 30
		next := []int{30, 60, 90, 120}
		idx := 0
		for i, v := range next {
			if v == current.ExpiryWarningDays {
				idx = (i + 1) % len(next)
				break
			}
		}
		current.ExpiryWarningDays = next[idx]
	}

	h.saveInventoryToState(state.Data, current)
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateChannelPost, state.Data, 0); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Failed to save", ShowAlert: true})
	}
	return c.Respond(&tb.CallbackResponse{})
}

// handleMyChatMember registers a chat when an admin adds the bot, and pauses it
// when the bot is removed or demoted. Telegram only delivers this update when
// the webhook explicitly requests my_chat_member.
func (h *AdminHandler) handleMyChatMember(c tb.Context) error {
	update := c.ChatMember()
	if update == nil || update.Chat == nil || update.NewChatMember == nil || update.NewChatMember.User == nil {
		return nil
	}
	if h.bot == nil || h.bot.Me == nil || update.NewChatMember.User.ID != h.bot.Me.ID {
		return nil
	}
	chat := update.Chat
	if !services.SupportedChannelChatType(string(chat.Type)) {
		return nil
	}
	ctx := context.Background()
	var senderID int64
	if update.Sender != nil {
		senderID = update.Sender.ID
	}
	senderAdmin := senderID != 0 && h.authz.IsAdmin(ctx, senderID)
	register, pause := channelRegistrationDecision(string(chat.Type), update.NewChatMember.Role, senderAdmin)
	if !register && !pause {
		log.Printf("ignored chat %d (%s): added by non-admin %d", chat.ID, chat.Type, senderID)
		return nil
	}
	companyID, err := h.senderCompany(ctx, h.workspaceID(c))
	if err != nil {
		log.Printf("could not update chat %d: %v", chat.ID, err)
		return nil
	}
	if pause {
		if err := h.supabase.SetChannelActive(ctx, companyID, chat.ID, false); err != nil && !errors.Is(err, services.ErrNotFound) {
			log.Printf("could not pause chat %d: %v", chat.ID, err)
		}
		return nil
	}
	target, err := h.supabase.RegisterChannel(ctx, companyID, chat.ID, chat.Title,
		string(chat.Type), chat.Username, senderID)
	if err != nil {
		log.Printf("could not register chat %d: %v", chat.ID, err)
		return nil
	}
	log.Printf("registered %s %s (%d) added by admin %d",
		services.ChannelChatTypeLabel(target.ChatType), channelTargetTitle(*target), target.ChatID, senderID)
	return nil
}

// channelRegistrationDecision separates registration from deactivation. A chat
// is registered only when an admin added the bot and the bot can post there. A
// removal or demotion pauses an existing target even when the update's sender
// is not an admin: the bot has left, so leaving the target active would only
// produce failed posts.
func channelRegistrationDecision(chatType string, role tb.MemberStatus, senderAdmin bool) (register, pause bool) {
	if !services.SupportedChannelChatType(chatType) {
		return false, false
	}
	if !channelBotCanPost(chatType, role) {
		return false, true
	}
	if !senderAdmin {
		return false, false
	}
	return true, false
}

func channelBotCanPost(chatType string, role tb.MemberStatus) bool {
	switch role {
	case tb.Left, tb.Kicked:
		return false
	case tb.Member, tb.Administrator, tb.Creator:
		if chatType == services.ChannelChatChannel {
			return role == tb.Administrator || role == tb.Creator
		}
		return true
	default:
		return false
	}
}
