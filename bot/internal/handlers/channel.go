package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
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
		"channel_company":   companyID,
		"channel_targets":   strings.Join(ids, ","),
		"channel_importer":  "",
		"channel_medicines": "",
		"channel_body":      "",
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

	offers, err := h.supabase.ListApprovedOffers(ctx, h.workspaceID(c), importerID, 20)
	if err != nil || len(offers) == 0 {
		return c.Send("That importer has no approved products right now.")
	}

	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateChannelPost {
		return c.Send("The channel composer expired. Start again with /channel.")
	}
	// Switching importer starts a fresh selection; keeping the old ids would
	// silently mix two catalogues into one post.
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

	return c.Send(fmt.Sprintf("📦 *%s*\n\nTap products to include them (%d selected).",
		escapeMD(offers[0].CompanyName), len(selected)), markup, tb.ModeMarkdown)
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

func (h *AdminHandler) buildChannelCard(ctx context.Context, workspaceID, importerID string, offers []services.Offer) (services.ChannelCard, error) {
	body := renderChannelBody(offers)
	profile, err := h.supabase.LoadCompanyProfile(ctx, workspaceID, importerID)
	if err != nil {
		profile = nil
	}
	if contact := renderChannelContact(profile); contact != "" {
		body += "\n\n" + contact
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
	if profile != nil && strings.TrimSpace(profile.Website) != "" {
		link := strings.TrimSpace(profile.Website)
		if !strings.Contains(link, "://") {
			link = "https://" + link
		}
		card.Buttons = []services.ChannelURLButton{{
			Text: "🌐 Visit supplier",
			URL:  link,
		}}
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
	card, err := h.buildChannelCard(ctx, h.workspaceID(c), importerID, chosen)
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
	card, err := h.buildChannelCard(ctx, h.workspaceID(c), importerID, chosen)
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
