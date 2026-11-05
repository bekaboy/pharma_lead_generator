package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// productHandler exposes the company owner's catalogue: view it, and submit
// products to the promotional organisation for review.
type productHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	owner    *CompanyHandler
}

func NewProductHandler(bot *tb.Bot, supabase *services.SupabaseClient, owner *CompanyHandler) *productHandler {
	return &productHandler{bot: bot, supabase: supabase, owner: owner}
}

func (h *productHandler) RegisterRoutes() {
	// /products belongs to the operator catalogue. An owner reaches their own
	// catalogue from the "📦 Catalog" reply button, so registering the owner
	// handler here would silently replace the admin one.
	h.bot.Handle("/products/submit", h.handleSubmit)
	h.bot.Handle("/products/pending", h.handlePendingReviews)
}

func statusMark(status string) string {
	switch status {
	case services.PromotionApproved:
		return "✅ approved"
	case services.PromotionSubmitted:
		return "⏳ awaiting review"
	case services.PromotionRejected:
		return "❌ rejected"
	default:
		return "📝 draft"
	}
}

func (h *productHandler) handleProducts(c tb.Context) error {
	ctx := context.Background()

	company := h.owner.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	products, err := h.supabase.ListCompanyProducts(ctx, company.ID)
	if err != nil {
		return c.Send("Could not load your catalogue.")
	}
	if len(products) == 0 {
		return c.Send("Your catalogue is empty.\n\nAdd products with ➕ Add Medicine, or upload a CSV with 📤 Bulk Upload.")
	}

	drafts, submitted, approved, rejected := 0, 0, 0, 0
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("💊 *%s — catalogue* (%d)\n\n", company.Name, len(products)))

	for i, p := range products {
		if i >= 25 {
			fmt.Fprintf(&sb, "\n…and %d more\n", len(products)-25)
			break
		}
		switch p.PromotionStatus {
		case services.PromotionDraft:
			drafts++
		case services.PromotionSubmitted:
			submitted++
		case services.PromotionApproved:
			approved++
		case services.PromotionRejected:
			rejected++
		}

		fmt.Fprintf(&sb, "%s %s", statusMark(p.PromotionStatus), p.Name)
		if p.Price > 0 {
			fmt.Fprintf(&sb, " — %.2f", p.Price)
		}
		if p.PromotionStatus == services.PromotionRejected && p.RejectionReason != "" {
			fmt.Fprintf(&sb, "\n   ↳ %s", p.RejectionReason)
		}
		sb.WriteString("\n")
	}

	fmt.Fprintf(&sb, "\n%d approved · %d awaiting review · %d draft · %d rejected",
		approved, submitted, drafts, rejected)

	if drafts > 0 {
		sb.WriteString("\n\nSend /products/submit when you're ready for review.")
	}

	return c.Send(sb.String(), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

// handleSubmit moves every draft product to submitted. Companies submit their
// whole catalogue; an admin reviews them individually.
func (h *productHandler) handleSubmit(c tb.Context) error {
	ctx := context.Background()

	company := h.owner.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	n, err := h.supabase.SubmitMedicines(ctx, company.ID)
	if err != nil {
		return c.Send("Could not submit your products: " + err.Error())
	}
	if n == 0 {
		return c.Send("Nothing to submit — you have no draft products. Add some with ➕ Add Medicine, or send /products to see their status.")
	}

	return c.Send(fmt.Sprintf(
		"📤 Submitted *%d* product(s) from *%s* for review.\n\nAn administrator will approve or reject them.",
		n, company.Name))
}

// handlePendingReviews tells the owner what still needs their attention.
func (h *productHandler) handlePendingReviews(c tb.Context) error {
	ctx := context.Background()

	company := h.owner.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	products, err := h.supabase.ListCompanyProducts(ctx, company.ID)
	if err != nil {
		return c.Send("Could not load your catalogue.")
	}

	var needsWork []string
	for _, p := range products {
		switch p.PromotionStatus {
		case services.PromotionRejected:
			needsWork = append(needsWork, fmt.Sprintf("❌ %s — %s", p.Name, p.RejectionReason))
		case services.PromotionDraft:
			needsWork = append(needsWork, fmt.Sprintf("📝 %s — not submitted yet", p.Name))
		}
	}

	if len(needsWork) == 0 {
		return c.Send("✅ Nothing needs your attention right now.")
	}

	var sb strings.Builder
	sb.WriteString("Needs attention:\n\n")
	for i, line := range needsWork {
		if i >= 15 {
			fmt.Fprintf(&sb, "\n…and %d more", len(needsWork)-15)
			break
		}
		sb.WriteString("• " + line + "\n")
	}
	return c.Send(sb.String())
}
