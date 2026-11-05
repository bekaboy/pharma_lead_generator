package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/importer"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

const maxRawBlockChars = 3500

var rawFieldLabels = map[string]string{
	"name":             "Name",
	"product_type":     "Type",
	"brand":            "Brand",
	"generic_name":     "Generic",
	"strength":         "Strength",
	"dosage_form":      "Form",
	"equipment_info":   "Model/Spec",
	"manufacturer":     "Manufacturer",
	"pack_size":        "Pack",
	"expiry_date":      "Expiry",
	"origin_country":   "Origin",
	"price":            "Price",
	"stock_qty":        "Stock",
	"units_per_box":    "Units per box",
	"boxes_per_carton": "Boxes per carton",
	"notes":            "Notes",
}

func (h *AdminHandler) startProductRawEditor(c tb.Context, product *services.MedicineListItem) error {
	ctx := context.Background()
	raw, err := h.supabase.ProductRawText(ctx, product.ID)
	if err != nil {
		if err == services.ErrNotFound {
			return c.Send("That product no longer exists.")
		}
		return c.Send("Could not load the original text.")
	}
	mode := "stored"
	if strings.TrimSpace(raw) == "" {
		raw = services.SynthesizeRawBlock(product)
		mode = "synthesized"
	}
	if raw == "" {
		return c.Send("This product has no text to edit. Use the field-by-field editor.")
	}
	if utf8.RuneCountInString(raw) > maxRawBlockChars {
		return c.Send(fmt.Sprintf("The stored text is longer than %d characters and cannot be edited here.", maxRawBlockChars))
	}

	data := map[string]string{
		"company_id":    product.CompanyID,
		"product_id":    product.ID,
		"product_short": services.ShortID(product.ID),
		"raw_original":  raw,
		"raw_mode":      mode,
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateProductRawEdit, data, 0); err != nil {
		return c.Send("❌ Could not start the text editor: " + err.Error())
	}
	return h.sendRawEditorPrompt(c, product, raw, mode)
}

func (h *AdminHandler) sendRawEditorPrompt(c tb.Context, product *services.MedicineListItem, raw, mode string) error {
	short := services.ShortID(product.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✖️ Cancel", Data: "praw:cancel"},
		tb.Btn{Text: "🧩 Field-by-field", Data: "prde:" + short + ":menu"},
	)
	intro := "Send the corrected block."
	if mode == "synthesized" {
		intro = "This product has no pasted source, so I built a block from its fields. Send the corrected block."
	}
	text := rawEditorPromptHTML(product.Name, intro, raw)
	if utf8.RuneCountInString(text) > telegramMessageLimit {
		return c.Send(fmt.Sprintf("📄 Edit original text — %s\n\n%s\n\n%s", product.Name, intro, raw), markup)
	}
	return c.Send(text, markup, tb.ModeHTML)
}

func rawEditorPromptHTML(name, intro, raw string) string {
	return fmt.Sprintf("<b>📄 Edit original text — %s</b>\n\n%s\n"+
		"Fields you leave out stay unchanged. Write <code>Field: -</code> to clear one.\n\n<pre>%s</pre>",
		html.EscapeString(name), html.EscapeString(intro), html.EscapeString(raw))
}

func (h *AdminHandler) sendRawEditorRetry(c tb.Context, product *services.MedicineListItem, raw, prefix string) error {
	short := services.ShortID(product.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✖️ Cancel", Data: "praw:cancel"},
		tb.Btn{Text: "🧩 Field-by-field", Data: "prde:" + short + ":menu"},
	)
	text := fmt.Sprintf("%s\n\nSend the block again.\n\n<pre>%s</pre>",
		html.EscapeString(prefix), html.EscapeString(raw))
	if utf8.RuneCountInString(text) > telegramMessageLimit {
		return c.Send(fmt.Sprintf("%s\n\nSend the block again.\n\n%s", prefix, raw), markup)
	}
	return c.Send(text, markup, tb.ModeHTML)
}

func (h *AdminHandler) HandleProductRawEditText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductRawEdit {
		return c.Send("The text editor has expired. Open the product again.")
	}
	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("That product no longer exists.")
	}
	if strings.EqualFold(strings.TrimSpace(c.Text()), "cancel") {
		h.fsm.ClearState(ctx, userID)
		return h.showProductEditMenu(c, product)
	}

	text := c.Text()
	if utf8.RuneCountInString(text) > maxRawBlockChars {
		return h.sendRawEditorRetry(c, product, state.Data["raw_original"],
			fmt.Sprintf("The block is too long (max %d characters).", maxRawBlockChars))
	}

	parsed, err := importer.ParseProductBlock(text)
	if err != nil {
		return h.sendRawEditorRetry(c, product, state.Data["raw_original"], "❌ "+err.Error())
	}
	if strings.TrimSpace(parsed.Product.Name) == "" {
		return h.sendRawEditorRetry(c, product, state.Data["raw_original"], "❌ Could not find a product name.")
	}

	oldRaw := state.Data["raw_original"]
	updates, changes := buildRawEditUpdates(product, parsed, oldRaw)
	pending, err := json.Marshal(updates)
	if err != nil {
		return h.sendRawEditorRetry(c, product, state.Data["raw_original"], "❌ Could not prepare those changes.")
	}

	state.Data["raw_pending"] = string(pending)
	state.Data["raw_new_text"] = parsed.Product.RawText
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductRawEdit, state.Data, 0); err != nil {
		return c.Send("❌ Could not save the review: " + err.Error())
	}
	return h.showRawEditDiff(c, product, changes, parsed.Warnings, oldRaw != parsed.Product.RawText)
}

func (h *AdminHandler) showRawEditDiff(c tb.Context, product *services.MedicineListItem, changes [][3]string, warnings []importer.RowError, rawChanged bool) error {
	const maxDiffChars = 3800
	var sb strings.Builder
	fmt.Fprintf(&sb, "<b>Review changes — %s</b>\n\n", html.EscapeString(product.Name))
	if len(changes) == 0 {
		sb.WriteString("No structured fields changed.")
	} else {
		for i, ch := range changes {
			oldValue := ch[1]
			newValue := ch[2]
			if oldValue == "" {
				oldValue = "not set"
			}
			if newValue == "" {
				newValue = "not set"
			}
			line := fmt.Sprintf("• <b>%s</b>: %s → %s\n",
				html.EscapeString(ch[0]), html.EscapeString(truncateRunes(oldValue, 120)),
				html.EscapeString(truncateRunes(newValue, 120)))
			if sb.Len()+len(line) > maxDiffChars {
				fmt.Fprintf(&sb, "• …and %d more changes\n", len(changes)-i)
				break
			}
			sb.WriteString(line)
		}
	}
	if rawChanged {
		sb.WriteString("\nThe original text block will be saved as sent.")
	}
	if len(warnings) > 0 {
		sb.WriteString("\n\n<b>Warnings</b>")
		for i, w := range warnings {
			line := fmt.Sprintf("\n• %s", html.EscapeString(truncateRunes(w.Msg, 160)))
			if sb.Len()+len(line) > maxDiffChars {
				fmt.Fprintf(&sb, "\n• …and %d more", len(warnings)-i)
				break
			}
			sb.WriteString(line)
		}
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "💾 Save", Data: "praw:save"},
		tb.Btn{Text: "✖️ Cancel", Data: "praw:cancel"},
	)
	inlineRow(markup, tb.Btn{Text: "✏️ Edit text again", Data: "praw:again"})
	return c.Send(sb.String(), markup, tb.ModeHTML)
}

func (h *AdminHandler) handleProductRawCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
	if short, ok := rawEditProductShort(data); ok {
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), short)
		if err != nil {
			return c.Send("Could not load that product.")
		}
		return h.startProductRawEditor(c, product)
	}

	switch {
	case parts[1] == "save":
		return h.saveRawEdit(c, ctx, userID)
	case parts[1] == "cancel":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		state, _ := h.fsm.GetState(ctx, userID)
		if state == nil || state.State != fsm.StateProductRawEdit {
			return c.Send("The text editor has expired. Open the product again.")
		}
		h.fsm.ClearState(ctx, userID)
		if state.Data["product_short"] == "" {
			return c.Send("Cancelled. Nothing was changed.")
		}
		product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
		if err != nil {
			return c.Send("Cancelled. Nothing was changed.")
		}
		return h.showProductEditMenu(c, product)

	case parts[1] == "again":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		state, _ := h.fsm.GetState(ctx, userID)
		if state == nil || state.State != fsm.StateProductRawEdit {
			return c.Send("The text editor has expired. Open the product again.")
		}
		product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
		if err != nil {
			return c.Send("That product no longer exists.")
		}
		raw := state.Data["raw_new_text"]
		if raw == "" {
			raw = state.Data["raw_original"]
		}
		return h.sendRawEditorPrompt(c, product, raw, state.Data["raw_mode"])
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
}

func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

func rawEditProductShort(data string) (string, bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || parts[0] != "praw" {
		return "", false
	}
	switch {
	case parts[1] == "edit":
		return parts[2], parts[2] != ""
	case parts[2] == "edit":
		return parts[1], parts[1] != ""
	}
	return "", false
}

func (h *AdminHandler) saveRawEdit(c tb.Context, ctx context.Context, userID int64) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductRawEdit {
		return c.Respond(&tb.CallbackResponse{Text: "That edit expired. Open the product again.", ShowAlert: true})
	}
	if state.Data["raw_pending"] == "" {
		return c.Respond(&tb.CallbackResponse{Text: "Nothing to save yet.", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}

	var updates map[string]string
	if err := json.Unmarshal([]byte(state.Data["raw_pending"]), &updates); err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("❌ Could not read the pending changes. Open the product again.")
	}
	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("That product no longer exists.")
	}
	before := *product
	if _, err := h.supabase.UpdateProduct(ctx, product.CompanyID, product.ID, userID, updates); err != nil {
		if err == services.ErrNotFound {
			h.fsm.ClearState(ctx, userID)
			return c.Send("That product no longer exists.")
		}
		return c.Send("❌ Could not save the changes: " + err.Error())
	}
	h.fsm.ClearState(ctx, userID)

	after, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), product.ID)
	if err != nil {
		return c.Send("✅ Saved, but the product could not be reloaded.")
	}
	if h.importer != nil {
		if profile, err := h.supabase.FindImporterForChat(ctx, userID); err == nil &&
			profile != nil && profile.ID == after.CompanyID {
			h.notifyRawEdit(profile, &before, after, updates)
			return h.importer.showProduct(c, profile, services.ShortID(after.ID))
		}
	}
	return h.showProductRaw(c, after)
}

func (h *AdminHandler) notifyRawEdit(profile *services.CompanyProfile, before, after *services.MedicineListItem, updates map[string]string) {
	fields := make([]string, 0, len(updates))
	for key := range updates {
		if key == "raw_text" {
			continue
		}
		if label, ok := rawFieldLabels[key]; ok {
			fields = append(fields, label)
		}
	}
	note := ""
	if before.PromotionStatus == services.PromotionApproved && after.PromotionStatus == services.PromotionSubmitted {
		note = " — returned to review"
	}
	if len(fields) == 0 {
		h.notifyAdminPromotion(fmt.Sprintf("✏️ *%s* edited the original text on *%s*%s",
			escapeMD(profile.Name), escapeMD(after.Name), note), services.ShortID(after.ID))
		return
	}
	h.notifyAdminPromotion(fmt.Sprintf("✏️ *%s* changed *%s* on *%s* via the original text%s",
		escapeMD(profile.Name), escapeMD(strings.Join(fields, ", ")),
		escapeMD(after.Name), note), services.ShortID(after.ID))
}

func buildRawEditUpdates(old *services.MedicineListItem, parsed *importer.PastedProduct, oldRaw string) (map[string]string, [][3]string) {
	updates := map[string]string{"raw_text": parsed.Product.RawText}
	changes := make([][3]string, 0, len(parsed.Fields))

	keys := []string{
		"name", "product_type", "brand", "generic_name", "strength", "dosage_form",
		"equipment_info", "manufacturer", "pack_size", "expiry_date", "origin_country", "price",
		"stock_qty", "units_per_box", "boxes_per_carton", "notes",
	}
	for _, key := range keys {
		if !parsed.Fields[key] {
			continue
		}
		newValue := rawProposedValue(parsed, key)
		if key == "name" && strings.TrimSpace(newValue) == "" {
			continue
		}
		oldValue := rawStoredValue(old, key)
		if strings.TrimSpace(oldValue) == strings.TrimSpace(newValue) {
			continue
		}
		updates[key] = newValue
		label := rawFieldLabels[key]
		changes = append(changes, [3]string{label, oldValue, newValue})
	}
	if oldRaw == parsed.Product.RawText {
		delete(updates, "raw_text")
	}
	return updates, changes
}

func rawStoredValue(p *services.MedicineListItem, key string) string {
	switch key {
	case "name":
		return p.Name
	case "product_type":
		return p.ProductType
	case "brand":
		return p.Brand
	case "generic_name":
		return p.GenericName
	case "strength":
		return p.Strength
	case "dosage_form":
		return p.DosageForm
	case "equipment_info":
		return p.EquipmentInfo
	case "manufacturer":
		return p.Manufacturer
	case "pack_size":
		return p.PackSize
	case "expiry_date":
		if p.ExpiryDate == nil {
			return ""
		}
		return p.ExpiryDate.Format("2006-01-02")
	case "origin_country":
		return p.OriginCountry
	case "price":
		if p.Price == 0 {
			return ""
		}
		return strconv.FormatFloat(p.Price, 'f', 2, 64)
	case "stock_qty":
		if p.StockQty == 0 {
			return ""
		}
		return strconv.Itoa(p.StockQty)
	case "units_per_box":
		if p.UnitsPerBox == 0 {
			return ""
		}
		return strconv.Itoa(p.UnitsPerBox)
	case "boxes_per_carton":
		if p.BoxesPerCarton == 0 {
			return ""
		}
		return strconv.Itoa(p.BoxesPerCarton)
	case "notes":
		return p.Notes
	}
	return ""
}

func rawProposedValue(parsed *importer.PastedProduct, key string) string {
	m := parsed.Product
	switch key {
	case "name":
		return m.Name
	case "product_type":
		return m.ProductType
	case "brand":
		return m.Brand
	case "generic_name":
		return m.GenericName
	case "strength":
		return m.Strength
	case "dosage_form":
		return m.DosageForm
	case "equipment_info":
		return m.EquipmentInfo
	case "manufacturer":
		return m.Manufacturer
	case "pack_size":
		return m.PackSize
	case "expiry_date":
		if m.ExpiryDate == nil {
			return ""
		}
		return m.ExpiryDate.Format("2006-01-02")
	case "origin_country":
		return m.OriginCountry
	case "price":
		if m.Price == 0 {
			return ""
		}
		return strconv.FormatFloat(m.Price, 'f', 2, 64)
	case "stock_qty":
		if m.StockQty == 0 {
			return ""
		}
		return strconv.Itoa(m.StockQty)
	case "units_per_box":
		if m.UnitsPerBox == 0 {
			return ""
		}
		return strconv.Itoa(m.UnitsPerBox)
	case "boxes_per_carton":
		if m.BoxesPerCarton == 0 {
			return ""
		}
		return strconv.Itoa(m.BoxesPerCarton)
	case "notes":
		return m.Notes
	}
	return ""
}
