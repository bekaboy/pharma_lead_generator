package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

const cataloguePageSize = 3

func (h *AdminHandler) showOrgProductCatalogue(c tb.Context, comp *services.Company, offset int) error {
	ctx := context.Background()
	if offset < 0 {
		offset = 0
	}
	ws := h.workspaceID(c)

	page, err := h.supabase.FindProducts(ctx, services.ProductQuery{
		WorkspaceID: ws,
		CompanyID:   comp.ID,
		Offset:      offset,
		Limit:       cataloguePageSize,
	})
	if err != nil {
		return c.Send("Could not load that catalogue.")
	}
	short := services.ShortID(comp.ID)
	if page.Empty() {
		if offset > 0 {
			return h.showOrgProductCatalogue(c, comp, 0)
		}
		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: "➕ Create product", Data: "orgp:" + short + ":new"},
			tb.Btn{Text: "📋 Paste products", Data: "orgp:" + short + ":paste"},
		)
		inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "orgp:" + short})
		return c.Send("📦 *"+escapeMD(comp.Name)+"* has no products yet.", markup, tb.ModeMarkdown)
	}

	ids := make([]string, 0, len(page.Items))
	for _, p := range page.Items {
		ids = append(ids, p.ID)
	}
	raws, err := h.supabase.RawTextsForProducts(ctx, ids)
	if err != nil {
		return c.Send("Could not load the product text.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📦 *%s — catalogue* — %s\n", escapeMD(comp.Name), page.Range())
	for _, p := range page.Items {
		sb.WriteString("\n")
		sb.WriteString(catalogueProductBlock(p, raws[p.ID]))
	}

	markup := &tb.ReplyMarkup{}
	for _, p := range page.Items {
		row := []tb.Btn{
			{Text: "Open " + truncateLabel(p.Name), Data: "prde:" + services.ShortID(p.ID) + ":menu"},
		}
		if strings.TrimSpace(raws[p.ID]) != "" {
			row = append(row, tb.Btn{Text: "📄 Original text", Data: "prde:" + services.ShortID(p.ID) + ":raw"})
		}
		inlineRow(markup, row...)
	}

	prev := offset - cataloguePageSize
	if prev < 0 {
		prev = 0
	}
	next := offset + cataloguePageSize
	var nav []tb.Btn
	if page.HasPrev() {
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: fmt.Sprintf("orgp:%s:view:%d", short, prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: fmt.Sprintf("orgp:%s:view:%d", short, next)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup, tb.Btn{Text: "↩ Back to products", Data: "orgp:" + short})
	return SendChunked(c, sb.String(), markup, tb.ModeMarkdown)
}

func catalogueProductBlock(p services.MedicineListItem, raw string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "💊 *%s*\n", productLabel(p))
	fmt.Fprintf(&sb, "Type: %s · Status: %s\n", services.ProductTypeLabel(p.ProductType), displayStatus(p.PromotionStatus))
	if p.GenericName != "" {
		fmt.Fprintf(&sb, "Generic: %s\n", escapeMD(p.GenericName))
	}
	if p.Brand != "" {
		fmt.Fprintf(&sb, "Brand: %s\n", escapeMD(p.Brand))
	}
	if p.Strength != "" {
		fmt.Fprintf(&sb, "Strength: %s\n", escapeMD(p.Strength))
	}
	if p.DosageForm != "" {
		fmt.Fprintf(&sb, "Form: %s\n", escapeMD(p.DosageForm))
	}
	if p.EquipmentName != "" && p.EquipmentName != p.Name {
		fmt.Fprintf(&sb, "Equipment: %s\n", escapeMD(p.EquipmentName))
	}
	if p.EquipmentInfo != "" {
		fmt.Fprintf(&sb, "Model/Spec: %s\n", escapeMD(p.EquipmentInfo))
	}
	if p.Manufacturer != "" {
		fmt.Fprintf(&sb, "Manufacturer: %s\n", escapeMD(p.Manufacturer))
	}
	if p.PackSize != "" {
		fmt.Fprintf(&sb, "Pack: %s\n", escapeMD(p.PackSize))
	}
	if p.OriginCountry != "" {
		fmt.Fprintf(&sb, "Origin: %s\n", escapeMD(p.OriginCountry))
	}
	fmt.Fprintf(&sb, "Price: %s · Stock: %s\n", priceOrUnset(p.Price), stockOrOut(p.StockQty))
	if p.BulkPrice > 0 || p.BulkMinQty > 0 {
		fmt.Fprintf(&sb, "Bulk: %s at %s\n", priceOrUnset(p.BulkPrice), qtyOrUnset(p.BulkMinQty))
	}
	if p.UnitsPerBox > 0 || p.BoxesPerCarton > 0 {
		fmt.Fprintf(&sb, "Packaging: %s per box · %s per carton\n",
			qtyOrUnset(p.UnitsPerBox), qtyOrUnset(p.BoxesPerCarton))
	}
	if p.ExpiryDate != nil {
		fmt.Fprintf(&sb, "Expiry: %s\n", p.ExpiryDate.Format("2006-01-02"))
	}
	if p.Notes != "" {
		fmt.Fprintf(&sb, "Notes: %s\n", escapeMD(p.Notes))
	}
	if p.HasImage {
		sb.WriteString("Image: yes\n")
	} else {
		sb.WriteString("Image: none\n")
	}
	fmt.Fprintf(&sb, "ID: `%s`\n", services.ShortID(p.ID))
	if strings.TrimSpace(raw) != "" {
		fmt.Fprintf(&sb, "Original: %s\n", escapeMD(snippetAround(raw, "", 160)))
	}
	return sb.String()
}

func displayStatus(status string) string {
	if strings.TrimSpace(status) == "" {
		return "draft"
	}
	return status
}

func priceOrUnset(v float64) string {
	if v <= 0 {
		return "not set"
	}
	return services.PriceText(v)
}

func stockOrOut(v int) string {
	if v == 0 {
		return "out of stock"
	}
	return services.StockText(v)
}

func qtyOrUnset(v int) string {
	if v == 0 {
		return "not set"
	}
	return fmt.Sprintf("%d", v)
}
