package handlers

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Admin-side promotion requests and the notifications that close the loop.

// requestAllPromotions asks the importer to confirm every draft or rejected
// product. The importer is the one who decides what may be advertised, so the
// admin never flips a row to approved on their behalf here.
func (h *AdminHandler) requestAllPromotions(c tb.Context, comp *services.Company) error {
	profile, err := h.supabase.LoadCompanyProfile(context.Background(), h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}
	if profile.OrgType != services.OrgTypeImport {
		return c.Send("Only importer catalogues use promotion requests.")
	}
	targets, err := h.supabase.RequestPromotionApproval(context.Background(), comp.ID, nil, c.Sender().ID)
	if err != nil {
		return c.Send("❌ Could not request approval: " + err.Error())
	}
	return h.finishPromotionRequest(c, profile, targets, "catalogue")
}

// requestProductPromotion asks about one product from its edit screen.
func (h *AdminHandler) requestProductPromotion(c tb.Context, product *services.MedicineListItem) error {
	profile, err := h.supabase.LoadCompanyProfile(context.Background(), h.workspaceID(c), product.CompanyID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}
	if profile.OrgType != services.OrgTypeImport {
		return c.Send("Only importer catalogues use promotion requests.")
	}
	targets, err := h.supabase.RequestPromotionApproval(context.Background(), product.CompanyID,
		[]string{product.ID}, c.Sender().ID)
	if err != nil {
		return c.Send("❌ Could not request approval: " + err.Error())
	}
	return h.finishPromotionRequest(c, profile, targets, product.Name)
}

func (h *AdminHandler) finishPromotionRequest(c tb.Context, profile *services.CompanyProfile, targets []services.PromotionTarget, label string) error {
	if len(targets) == 0 {
		return c.Send("Nothing to request: no draft or rejected products in " + label + ".")
	}
	ctx := context.Background()
	channel, err := h.notifyImporterRequest(ctx, profile, targets)
	if err != nil {
		return c.Send(fmt.Sprintf("✅ Marked %d product(s) for review, but the importer could not be notified: %v",
			len(targets), err))
	}
	return c.Send(fmt.Sprintf("✅ Requested approval for *%d* product(s) via %s.\n\n%s",
		len(targets), channel, escapeMD(targetNames(targets))), tb.ModeMarkdown)
}

func targetNames(targets []services.PromotionTarget) string {
	names := make([]string, 0, len(targets))
	for i, t := range targets {
		if i == 4 {
			names = append(names, fmt.Sprintf("and %d more", len(targets)-4))
			break
		}
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}

// notifyImporterRequest DMs a linked importer, or sends the invite by SMS when
// the organisation has not connected Telegram yet.
func (h *AdminHandler) notifyImporterRequest(ctx context.Context, profile *services.CompanyProfile, targets []services.PromotionTarget) (string, error) {
	body := fmt.Sprintf("📨 *%s* asks you to review %d product(s) for promotion:\n%s\n\n"+
		"Approve what may be advertised; decline anything that should not.",
		escapeMD(profile.Name), len(targets), escapeMD(targetNames(targets)))

	if profile.TelegramChatID != 0 {
		markup := &tb.ReplyMarkup{}
		inlineRow(markup, tb.Btn{Text: "📋 Review requests", Data: "own:requests"})
		if h.bot == nil {
			return "", fmt.Errorf("telegram is not available")
		}
		if _, err := h.bot.Send(tb.ChatID(profile.TelegramChatID), body, markup, tb.ModeMarkdown); err != nil {
			return "", err
		}
		return "Telegram", nil
	}

	phone := strings.TrimSpace(profile.Phone)
	if phone == "" {
		return "", fmt.Errorf("no Telegram link and no phone number")
	}

	// Use the workspace's own sender and API key.
	httpsms, err := h.httpsmsForWorkspace(ctx, profile.WorkspaceID)
	if err != nil {
		return "", err
	}

	token, _, err := h.supabase.NewOrgInvite(ctx, profile.ID, 0)
	if err != nil {
		return "", fmt.Errorf("create invite: %w", err)
	}
	link := services.OrgInviteLink(h.cfg.TelegramBotUsername, token)
	if link == "" {
		return "", fmt.Errorf("TELEGRAM_BOT_USERNAME is not set")
	}
	sms := fmt.Sprintf("%s asked you to review %d product(s) for promotion. Open %s to approve or decline.",
		profile.Name, len(targets), link)
	requestID := fmt.Sprintf("promo-request-%s-%d", services.ShortID(profile.ID), time.Now().Unix())
	if _, err := httpsms.SendSMS(ctx, phone, sms, requestID); err != nil {
		return "", err
	}
	return "SMS", nil
}

// notifyAdminPromotion tells every operator about an importer decision or edit.
// It is fire-and-forget: a failed notification must never fail the action the
// importer just took.
func (h *AdminHandler) notifyAdminPromotion(text, productShort string) {
	if h.bot == nil {
		return
	}
	markup := &tb.ReplyMarkup{}
	if productShort != "" {
		inlineRow(markup, tb.Btn{Text: "🔎 Review", Data: "prde:" + productShort + ":menu"})
	}
	for _, id := range h.cfg.AdminChatIDs() {
		_, _ = h.bot.Send(tb.ChatID(id), text, markup, tb.ModeMarkdown)
	}
}
