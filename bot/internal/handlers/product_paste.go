package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/importer"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

const pasteSampleBlock = `5. Amyn 250 Capsule (Amoxicillin 250 mg capsule)
💰370 Birr
📦 150 pk
⏰ 05/2029`

func (h *AdminHandler) startProductPaste(c tb.Context, comp *services.Company) error {
	ctx := context.Background()
	short := services.ShortID(comp.ID)
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, short)

	data := map[string]string{
		"company_id": comp.ID,
		"org_short":  short,
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateProductPaste, data, 0); err != nil {
		return c.Send("❌ Could not start the paste session: " + err.Error())
	}

	return c.Send(fmt.Sprintf("📋 *Paste products for %s*\n\n"+
		"Paste all products in one message. I will split them into separate products "+
		"and show every change before saving.\n\n"+
		"Keep each product as its own block. Numbering and emoji are preserved.\n\n"+
		"%s", escapeMD(comp.Name), pasteSampleBlock),
		productCancelMarkup(short), tb.ModeMarkdown)
}

func productCancelMarkup(short string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	data := "prodcancel:"
	if short != "" {
		data += short
	}
	inlineRow(m, tb.Btn{Text: "✖️ Cancel", Data: data})
	return m
}

func (h *AdminHandler) HandleProductPasteText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil {
		return c.Send("Could not read the session. Try again in a moment.")
	}
	if state == nil || state.State != fsm.StateProductPaste {
		return c.Send("The paste session has expired. Open the organisation's Products screen and start again.")
	}

	companyID := state.Data["company_id"]
	short := state.Data["org_short"]
	if companyID == "" {
		_ = h.fsm.ClearState(ctx, userID)
		return c.Send("❌ This paste session has no organisation attached. Start again from the organisation's Products screen.")
	}

	if strings.EqualFold(strings.TrimSpace(c.Text()), "cancel") {
		_ = h.fsm.ClearState(ctx, userID)
		comp, err := h.supabase.GetCompanyByID(ctx, h.workspaceID(c), companyID)
		if err != nil {
			return c.Send("Paste cancelled.")
		}
		return h.showOrgProductsMenu(c, comp)
	}

	parsed, err := importer.ParsePastedProducts(c.Text())
	if err != nil {
		return h.sendPasteRetry(c, short, "❌ "+err.Error(), nil)
	}
	if len(parsed.Rows) == 0 {
		return h.sendPasteRetry(c, short, "No usable products were found in that message.", parsed.Rejected)
	}

	medicines := make([]services.Medicine, 0, len(parsed.Rows))
	for _, row := range parsed.Rows {
		medicines = append(medicines, row.Product)
	}

	batch, err := h.supabase.StagePastedProductImports(ctx, companyID, medicines, userID)
	if err != nil {
		return h.sendPasteRetry(c, short, "❌ Could not stage those products: "+err.Error(), nil)
	}

	comp, err := h.supabase.GetCompanyByID(ctx, h.workspaceID(c), companyID)
	if err != nil {
		return c.Send("The products were staged, but I could not load the organisation. Open its Products screen to continue.")
	}

	_ = h.fsm.ClearState(ctx, userID)
	_ = h.fsm.SetActiveOrg(ctx, userID, short)

	return h.sendImportPreview(c, ctx, comp, batch, parsed.Rejected, parsed.Warnings)
}

func (h *AdminHandler) sendPasteRetry(c tb.Context, short, prefix string, rejected []importer.RowError) error {
	var sb strings.Builder
	sb.WriteString(prefix)
	sb.WriteString("\n\nSend the blocks again, or press Cancel.")
	if len(rejected) > 0 {
		sb.WriteString("\n\n*What needs fixing:*")
		for i, r := range rejected {
			if i >= 5 {
				fmt.Fprintf(&sb, "\n  …and %d more", len(rejected)-5)
				break
			}
			fmt.Fprintf(&sb, "\n  • block %d: %s", r.Row, r.Msg)
		}
	}
	return c.Send(sb.String(), productCancelMarkup(short), tb.ModeMarkdown)
}
