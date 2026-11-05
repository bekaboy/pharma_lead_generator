package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// ImporterHandler is the importer's side of the bot.
//
// The binding is the security boundary: the company comes from the chat's
// persisted telegram_chat_id, never from a callback payload, so an importer can
// only ever see the catalogue bound to their account.
type ImporterHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	admin    *AdminHandler
	// enabled gates the self-service surface. Importer management through the
	// admin screens keeps working when it is off.
	enabled bool
}

func NewImporterHandler(bot *tb.Bot, supabase *services.SupabaseClient, admin *AdminHandler) *ImporterHandler {
	return &ImporterHandler{bot: bot, supabase: supabase, admin: admin, enabled: true}
}

// WithEnabled turns the importer's own menu on or off.
func (h *ImporterHandler) WithEnabled(enabled bool) *ImporterHandler {
	h.enabled = enabled
	return h
}

func (h *ImporterHandler) disabled(c tb.Context) error {
	return c.Send("Importer self-service is turned off on this deployment. Contact the operator to change a product.")
}

// HandleInviteStart consumes an i_<token> deep link and binds the chat.
func (h *ImporterHandler) HandleInviteStart(c tb.Context, token string) error {
	_, err := h.supabase.ConsumeOrgInvite(context.Background(), token, c.Sender().ID)
	switch {
	case errors.Is(err, services.ErrInviteInvalid):
		return c.Send("This invite link is invalid, used already, or expired.\n\n" +
			"Ask the operator for a fresh one.")
	case errors.Is(err, services.ErrCompanyBound):
		return c.Send("This organisation is already linked to a different Telegram account.\n\n" +
			"Ask the operator to reset the connection first.")
	case err != nil:
		return c.Send("Could not complete the invitation. Please try again.")
	}

	return h.RenderBoundMenu(c)
}

// StartAddProduct sends a bound importer into the shared product builder. The
// legacy seven-step medicine flow is left for unbound owners only.
func (h *ImporterHandler) StartAddProduct(c tb.Context) error {
	if !h.enabled {
		return h.disabled(c)
	}
	profile, err := h.supabase.FindImporterForChat(context.Background(), c.Sender().ID)
	if err != nil || profile == nil {
		return c.Send("This account is not linked to an importer. Ask the operator for an invite link.")
	}
	return h.admin.startProductCreateFor(c, profile.ID, services.PromotionSubmitted)
}

// RenderBoundMenu resolves the importer from the chat, for /start.
func (h *ImporterHandler) RenderBoundMenu(c tb.Context) error {
	profile, err := h.supabase.FindImporterForChat(context.Background(), c.Sender().ID)
	if err != nil || profile == nil {
		return c.Send("This account is not linked to an importer. Ask the operator for an invite link.")
	}
	return h.renderMenu(c, profile)
}

func (h *ImporterHandler) renderMenu(c tb.Context, profile *services.CompanyProfile) error {
	note := ""
	if profile.PromotionsPaused {
		note = "\n\n⏸ Your promotions are paused. Your products stay hidden from offers until you resume."
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "📦 My products", Data: "own:list:0"})
	inlineRow(markup, tb.Btn{Text: "➕ Add product", Data: "own:new"})
	inlineRow(markup,
		tb.Btn{Text: "⏳ Needs attention", Data: "own:needs"},
		tb.Btn{Text: "📋 Requests", Data: "own:requests"},
	)
	if profile.PromotionsPaused {
		inlineRow(markup, tb.Btn{Text: "▶️ Resume promotions", Data: "own:resume"})
	} else {
		inlineRow(markup, tb.Btn{Text: "⏸ Pause promotions", Data: "own:pause"})
	}

	return c.Send(fmt.Sprintf("📦 *%s*\n\nYour products and approvals live here.%s",
		escapeMD(profile.Name), note), markup, tb.ModeMarkdown)
}

// HandleCallback routes the own: namespace. Every action resolves the company
// from the chat first.
func (h *ImporterHandler) HandleCallback(c tb.Context, data string) error {
	if !h.enabled {
		return c.Respond(&tb.CallbackResponse{Text: "Importer self-service is off", ShowAlert: true})
	}
	profile, err := h.supabase.FindImporterForChat(context.Background(), c.Sender().ID)
	if err != nil || profile == nil {
		return c.Respond(&tb.CallbackResponse{Text: "This account is not linked to an importer", ShowAlert: true})
	}

	switch {
	case data == "own:menu":
		return h.renderMenu(c, profile)
	case data == "own:new":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.admin.startProductCreateFor(c, profile.ID, services.PromotionSubmitted)
	case data == "own:pause":
		return h.confirmPause(c, profile)
	case data == "own:pause:yes":
		return h.setPaused(c, profile, true)
	case data == "own:resume":
		return h.setPaused(c, profile, false)
	case data == "own:nudge:no":
		return h.handleNudgeReply(c, profile, false)
	case data == "own:nudge:yes":
		return h.handleNudgeReply(c, profile, true)
	case data == "own:needs":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showFiltered(c, profile, "needs", 0)
	case data == "own:requests":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showFiltered(c, profile, "requests", 0)
	case strings.HasPrefix(data, "own:list:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(data, "own:list:"), 0)
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showList(c, profile, "", offset)
	case strings.HasPrefix(data, "own:needs:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(data, "own:needs:"), 0)
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showFiltered(c, profile, "needs", offset)
	case strings.HasPrefix(data, "own:requests:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(data, "own:requests:"), 0)
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showFiltered(c, profile, "requests", offset)
	case strings.HasPrefix(data, "own:fields:"):
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showFields(c, profile, strings.TrimPrefix(data, "own:fields:"))
	case strings.HasPrefix(data, "own:edit:"):
		parts := strings.Split(strings.TrimPrefix(data, "own:edit:"), ":")
		if len(parts) != 2 {
			return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
		}
		product, ok := h.ownedProduct(c, profile, parts[0])
		if !ok {
			return nil
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.admin.startProductEditField(c, product, parts[1])
	case strings.HasPrefix(data, "own:approve:"):
		return h.decide(c, profile, strings.TrimPrefix(data, "own:approve:"), true)
	case strings.HasPrefix(data, "own:decline:"):
		short := strings.TrimPrefix(data, "own:decline:")
		if strings.HasSuffix(short, ":yes") {
			return h.decide(c, profile, strings.TrimSuffix(short, ":yes"), false)
		}
		return h.confirmDecline(c, short)
	case strings.HasPrefix(data, "own:prod:"):
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showProduct(c, profile, strings.TrimPrefix(data, "own:prod:"))
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func (h *ImporterHandler) products(profile *services.CompanyProfile) ([]services.MedicineListItem, error) {
	return h.supabase.ListCompanyProducts(context.Background(), profile.ID)
}

func (h *ImporterHandler) showList(c tb.Context, profile *services.CompanyProfile, filter string, offset int) error {
	products, err := h.products(profile)
	if err != nil {
		return c.Send("Could not load your products. Please try again.")
	}
	return h.renderProductPage(c, profile, products, filter, offset, "📦 *My products*")
}

func (h *ImporterHandler) showFiltered(c tb.Context, profile *services.CompanyProfile, filter string, offset int) error {
	products, err := h.products(profile)
	if err != nil {
		return c.Send("Could not load your products. Please try again.")
	}
	var filtered []services.MedicineListItem
	for _, p := range products {
		switch filter {
		case "needs":
			if p.PromotionStatus == services.PromotionDraft || p.PromotionStatus == services.PromotionRejected {
				filtered = append(filtered, p)
			}
		case "requests":
			if p.PromotionStatus == services.PromotionSubmitted {
				filtered = append(filtered, p)
			}
		}
	}
	title := "⏳ *Needs attention*"
	if filter == "requests" {
		title = "📋 *Waiting for your approval*"
	}
	if len(filtered) == 0 {
		return c.Send(strings.TrimSuffix(title, "*")+"*\n\nNothing here right now.", importerBackButton(), tb.ModeMarkdown)
	}
	return h.renderProductPage(c, profile, filtered, filter, offset, title)
}

func (h *ImporterHandler) renderProductPage(c tb.Context, profile *services.CompanyProfile,
	products []services.MedicineListItem, filter string, offset int, title string) error {

	const pageSize = 6
	if offset < 0 {
		offset = 0
	}
	if offset >= len(products) {
		offset = 0
	}
	end := offset + pageSize
	if end > len(products) {
		end = len(products)
	}

	var sb strings.Builder
	sb.WriteString(title)
	sb.WriteString("\n\n")
	markup := &tb.ReplyMarkup{}
	for _, p := range products[offset:end] {
		price := services.PriceText(p.Price)
		if price != "" {
			fmt.Fprintf(&sb, "%s *%s* · %s\n", promotionMark(p.PromotionStatus), escapeMD(p.Name), price)
		} else {
			fmt.Fprintf(&sb, "%s *%s*\n", promotionMark(p.PromotionStatus), escapeMD(p.Name))
		}
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(promotionMark(p.PromotionStatus) + " " + p.Name),
			Data: "own:prod:" + services.ShortID(p.ID),
		})
	}

	base := "own:list:"
	if filter == "needs" {
		base = "own:needs:"
	} else if filter == "requests" {
		base = "own:requests:"
	}
	var nav []tb.Btn
	if offset > 0 {
		prev := offset - pageSize
		if prev < 0 {
			prev = 0
		}
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: base + fmt.Sprint(prev)})
	}
	if end < len(products) {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: base + fmt.Sprint(end)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup, tb.Btn{Text: "➕ Add product", Data: "own:new"})
	inlineRow(markup, tb.Btn{Text: "↩ Menu", Data: "own:menu"})

	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

func promotionMark(status string) string {
	switch status {
	case services.PromotionApproved:
		return "✅"
	case services.PromotionSubmitted:
		return "📨"
	case services.PromotionRejected:
		return "❌"
	default:
		return "📝"
	}
}

func (h *ImporterHandler) ownedProduct(c tb.Context, profile *services.CompanyProfile, short string) (*services.MedicineListItem, bool) {
	product, err := h.supabase.ProductByShortID(context.Background(), profile.WorkspaceID, short)
	if errors.Is(err, services.ErrNotFound) {
		_ = c.Respond(&tb.CallbackResponse{Text: "Product not found", ShowAlert: true})
		return nil, false
	}
	if err != nil {
		_ = c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
		return nil, false
	}
	if product.CompanyID != profile.ID {
		_ = c.Respond(&tb.CallbackResponse{Text: "That product belongs to another organisation", ShowAlert: true})
		return nil, false
	}
	return product, true
}

func (h *ImporterHandler) showProduct(c tb.Context, profile *services.CompanyProfile, short string) error {
	product, ok := h.ownedProduct(c, profile, short)
	if !ok {
		return nil
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s *%s*\n", promotionMark(product.PromotionStatus), escapeMD(product.Name))
	fmt.Fprintf(&sb, "ID: `%s` · %s\n", services.ShortID(product.ID), promotionStatusLabel(product.PromotionStatus))
	for _, row := range []struct{ label, value string }{
		{"Generic", product.GenericName},
		{"Equipment", product.EquipmentName},
		{"Brand", product.Brand},
		{"Strength", product.Strength},
		{"Form", product.DosageForm},
		{"Info", product.EquipmentInfo},
		{"Origin", product.OriginCountry},
		{"Price", services.PriceText(product.Price)},
		{"Bulk", services.PriceText(product.BulkPrice)},
		{"Stock", services.StockText(product.StockQty)},
	} {
		if v := strings.TrimSpace(row.value); v != "" {
			fmt.Fprintf(&sb, "%s: %s\n", row.label, escapeMD(v))
		}
	}
	if strings.TrimSpace(product.RejectionReason) != "" {
		fmt.Fprintf(&sb, "\n❌ %s\n", escapeMD(product.RejectionReason))
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "✏️ Update", Data: "own:fields:" + services.ShortID(product.ID)})
	if product.PromotionStatus != services.PromotionApproved {
		inlineRow(markup, tb.Btn{Text: "✅ Approve", Data: "own:approve:" + services.ShortID(product.ID)})
	}
	if product.PromotionStatus == services.PromotionSubmitted || product.PromotionStatus == services.PromotionApproved {
		inlineRow(markup, tb.Btn{Text: "🚫 Decline", Data: "own:decline:" + services.ShortID(product.ID)})
	}
	inlineRow(markup, tb.Btn{Text: "↩ Products", Data: "own:list:0"})

	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

func promotionStatusLabel(status string) string {
	switch status {
	case services.PromotionApproved:
		return "approved"
	case services.PromotionSubmitted:
		return "needs your approval"
	case services.PromotionRejected:
		return "declined"
	default:
		return "draft"
	}
}

func (h *ImporterHandler) showFields(c tb.Context, profile *services.CompanyProfile, short string) error {
	product, ok := h.ownedProduct(c, profile, short)
	if !ok {
		return nil
	}
	markup := &tb.ReplyMarkup{}
	for _, f := range productEditFields {
		value := strings.TrimSpace(f.value(product))
		if value == "" {
			value = "not set"
		}
		inlineRow(markup, tb.Btn{
			Text: f.label + ": " + truncateLabel(value),
			Data: "own:edit:" + services.ShortID(product.ID) + ":" + f.key,
		})
	}
	inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "own:prod:" + services.ShortID(product.ID)})
	return c.Send(fmt.Sprintf("✏️ *%s*\n\nChoose the field to change.\n"+
		"Price, stock and packaging go live immediately. Name, type, brand, strength, "+
		"form, origin and expiry return the product for review.",
		escapeMD(product.Name)), markup, tb.ModeMarkdown)
}

func (h *ImporterHandler) decide(c tb.Context, profile *services.CompanyProfile, short string, approve bool) error {
	product, ok := h.ownedProduct(c, profile, short)
	if !ok {
		return nil
	}

	status := services.PromotionRejected
	reason := "declined by the importer"
	label := "Declined"
	if approve {
		status = services.PromotionApproved
		reason = ""
		label = "Approved"
	}
	if err := h.supabase.SetProductPromotionStatus(context.Background(), profile.ID, product.ID, status, reason, c.Sender().ID); err != nil {
		return c.Send("Could not update the product. Please try again.")
	}
	verb := "declined"
	if approve {
		verb = "approved"
	}
	log.Printf("promotion: %s %s by importer %s", services.ShortID(product.ID), verb, services.ShortID(profile.ID))
	h.admin.notifyAdminPromotion(fmt.Sprintf("📣 *%s* %s *%s* for promotion.",
		escapeMD(profile.Name), verb, escapeMD(product.Name)), services.ShortID(product.ID))
	if err := c.Respond(&tb.CallbackResponse{Text: label}); err != nil {
		return err
	}
	return h.showProduct(c, profile, short)
}

func (h *ImporterHandler) confirmDecline(c tb.Context, short string) error {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "Yes, decline", Data: "own:decline:" + short + ":yes"},
		tb.Btn{Text: "Cancel", Data: "own:prod:" + short},
	)
	return c.Send("Decline this product? It will stop appearing in offers.", markup)
}

func (h *ImporterHandler) confirmPause(c tb.Context, profile *services.CompanyProfile) error {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "Yes, pause", Data: "own:pause:yes"},
		tb.Btn{Text: "Cancel", Data: "own:menu"},
	)
	return c.Send("Pause all promotions?\n\nYour products stay approved but disappear "+
		"from the buyer offers list until you resume.", markup)
}

func (h *ImporterHandler) setPaused(c tb.Context, profile *services.CompanyProfile, paused bool) error {
	if err := h.supabase.SetPromotionsPaused(context.Background(), profile.ID, paused); err != nil {
		return c.Send("Could not update promotions. Please try again.")
	}
	if paused {
		h.admin.notifyAdminPromotion(fmt.Sprintf("⏸ *%s* paused promotions.", escapeMD(profile.Name)), "")
		return c.Send("⏸ Promotions paused. Your products are hidden until you resume.", importerBackButton())
	}
	h.admin.notifyAdminPromotion(fmt.Sprintf("▶️ *%s* resumed promotions.", escapeMD(profile.Name)), "")
	return c.Send("▶️ Promotions resumed. Your approved products are live again.", importerBackButton())
}

func importerBackButton() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "↩ Menu", Data: "own:menu"})
	return m
}
