package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The products screen reached from an organisation card.
//
// It is the create/edit/delete surface for one organisation's catalogue: a
// manual builder, a staged file import, a two-column grid of products with a
// delete button each, and a field-by-field editor for a single product.

// showOrgProductsMenu is the entry screen.
func (h *AdminHandler) showOrgProductsMenu(c tb.Context, comp *services.Company) error {
	ctx := context.Background()
	h.clearLicenceUploadState(ctx, c.Sender().ID)
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}
	short := services.ShortID(profile.ID)

	drafts, rejected := 0, 0
	if profile.OrgType == services.OrgTypeImport {
		drafts, _ = h.supabase.SubmissionCount(ctx, profile.ID, services.PromotionDraft)
		rejected, _ = h.supabase.SubmissionCount(ctx, profile.ID, services.PromotionRejected)
	}

	return c.Send(fmt.Sprintf("📦 *Products — %s*\n\n%d in the catalogue.\n"+
		"Create one by hand, import a file, or edit what is already there.",
		escapeMD(profile.Name), profile.ProductCount),
		orgProductsMenuMarkup(short, drafts, rejected), tb.ModeMarkdown)
}

func orgProductsMenuMarkup(short string, drafts, rejected int) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "➕ Create product", Data: "orgp:" + short + ":new"},
		tb.Btn{Text: "✏️ Edit products", Data: "orgp:" + short + ":list:0"},
	)
	inlineRow(markup,
		tb.Btn{Text: "👁 View products", Data: "orgp:" + short + ":view:0"},
		tb.Btn{Text: "📋 Paste products", Data: "orgp:" + short + ":paste"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📥 Import file", Data: "orgp:" + short + ":import"},
		tb.Btn{Text: "📄 Template", Data: "tpl:products:csv"},
	)
	if drafts+rejected > 0 {
		inlineRow(markup, tb.Btn{
			Text: fmt.Sprintf("📨 Request approval (%d)", drafts+rejected),
			Data: "orgp:" + short + ":request",
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "org:" + short + ":view"},
		homeButton(),
	)
	return markup
}

// showOrgImport explains the file flow and points at the template. The active
// organisation is set so the upload that follows is attributed correctly.
func (h *AdminHandler) showOrgImport(c tb.Context, comp *services.Company) error {
	ctx := context.Background()
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))

	short := services.ShortID(comp.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📄 CSV template", Data: "tpl:products:csv"},
		tb.Btn{Text: "📊 Excel template", Data: "tpl:products:xlsx"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📋 Paste products", Data: "orgp:" + short + ":paste"},
		tb.Btn{Text: "✍️ Add one by hand", Data: "orgpc:" + short},
	)
	inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "orgp:" + short})
	return c.Send(fmt.Sprintf("📥 *Import products for %s*\n\n"+
		"Paste a numbered list, download a template, or add one product by hand.\n\n"+
		"Everything is shown to you before anything is written.\n\n"+
		"A row needs a generic name, an equipment name or a brand.\n"+
		"Product images are added later from Edit products → product → Add product image.",
		escapeMD(comp.Name)), markup, tb.ModeMarkdown)
}

// showOrgProductsList draws the edit grid: one row per product with the name on
// the left and a delete button on the right.
func (h *AdminHandler) showOrgProductsList(c tb.Context, comp *services.Company, offset int) error {
	ctx := context.Background()
	if offset < 0 {
		offset = 0
	}

	page, err := h.supabase.FindProducts(ctx, services.ProductQuery{
		WorkspaceID: h.workspaceID(c),
		CompanyID:   comp.ID,
		Offset:      offset,
		Limit:       services.DefaultPageSize,
	})
	if err != nil {
		return c.Send("Could not load that catalogue.")
	}

	short := services.ShortID(comp.ID)
	if page.Empty() {
		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: "➕ Create product", Data: "orgp:" + short + ":new"},
			tb.Btn{Text: "📋 Paste products", Data: "orgp:" + short + ":paste"},
		)
		inlineRow(markup,
			tb.Btn{Text: "📥 Import file", Data: "orgp:" + short + ":import"},
			tb.Btn{Text: "↩ Back", Data: "orgp:" + short},
		)
		text := "📦 *" + escapeMD(comp.Name) + "* has no products yet."
		if offset > 0 {
			return h.showOrgProductsList(c, comp, 0)
		}
		return c.Send(text, markup, tb.ModeMarkdown)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "✏️ *%s — products* — %s\n\nTap a product to open its original text.", escapeMD(comp.Name), page.Range())

	markup := &tb.ReplyMarkup{}
	for _, p := range page.Items {
		inlineRow(markup,
			tb.Btn{Text: truncateLabel(p.Name), Data: "prde:" + services.ShortID(p.ID) + ":raw"},
			tb.Btn{Text: "🗑 Delete", Data: "prdd:" + services.ShortID(p.ID)},
		)
	}

	prev := offset - services.DefaultPageSize
	if prev < 0 {
		prev = 0
	}
	next := offset + services.DefaultPageSize
	nav := []tb.Btn{}
	if page.HasPrev() {
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: fmt.Sprintf("orgp:%s:list:%d", short, prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: fmt.Sprintf("orgp:%s:list:%d", short, next)})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup,
		tb.Btn{Text: "➕ Create product", Data: "orgp:" + short + ":new"},
		tb.Btn{Text: "📋 Paste products", Data: "orgp:" + short + ":paste"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📥 Import", Data: "orgp:" + short + ":import"},
		tb.Btn{Text: "↩ Back", Data: "orgp:" + short},
	)
	return SendChunked(c, sb.String(), markup, tb.ModeMarkdown)
}

// ---- product editing -------------------------------------------------------

type productEditField struct {
	key   string
	label string
	value func(*services.MedicineListItem) string
}

var productEditFields = []productEditField{
	{key: "product_type", label: "Type", value: func(p *services.MedicineListItem) string {
		return services.ProductTypeLabel(p.ProductType)
	}},
	{key: "name", label: "Name", value: func(p *services.MedicineListItem) string { return p.Name }},
	{key: "generic_name", label: "Generic", value: func(p *services.MedicineListItem) string { return p.GenericName }},
	{key: "equipment_name", label: "Equipment", value: func(p *services.MedicineListItem) string { return p.EquipmentName }},
	{key: "brand", label: "Brand", value: func(p *services.MedicineListItem) string { return p.Brand }},
	{key: "dosage_form", label: "Form", value: func(p *services.MedicineListItem) string { return p.DosageForm }},
	{key: "strength", label: "Strength", value: func(p *services.MedicineListItem) string { return p.Strength }},
	{key: "equipment_info", label: "Equipment info", value: func(p *services.MedicineListItem) string { return p.EquipmentInfo }},
	{key: "expiry_date", label: "Expiry", value: func(p *services.MedicineListItem) string {
		if p.ExpiryDate == nil {
			return ""
		}
		return p.ExpiryDate.Format("2006-01-02")
	}},
	{key: "origin_country", label: "Origin", value: func(p *services.MedicineListItem) string { return p.OriginCountry }},
	{key: "manufacturer", label: "Manufacturer", value: func(p *services.MedicineListItem) string { return p.Manufacturer }},
	{key: "pack_size", label: "Pack size", value: func(p *services.MedicineListItem) string { return p.PackSize }},
	{key: "notes", label: "Notes", value: func(p *services.MedicineListItem) string { return p.Notes }},
	{key: "price", label: "Price", value: func(p *services.MedicineListItem) string { return services.PriceText(p.Price) }},
	{key: "bulk_price", label: "Bulk price", value: func(p *services.MedicineListItem) string {
		if p.BulkPrice == 0 {
			return ""
		}
		return services.PriceText(p.BulkPrice)
	}},
	{key: "bulk_min_qty", label: "Bulk min", value: func(p *services.MedicineListItem) string {
		if p.BulkMinQty == 0 {
			return ""
		}
		return fmt.Sprintf("%d", p.BulkMinQty)
	}},
	{key: "units_per_box", label: "Per box", value: func(p *services.MedicineListItem) string {
		if p.UnitsPerBox == 0 {
			return ""
		}
		return fmt.Sprintf("%d", p.UnitsPerBox)
	}},
	{key: "boxes_per_carton", label: "Per carton", value: func(p *services.MedicineListItem) string {
		if p.BoxesPerCarton == 0 {
			return ""
		}
		return fmt.Sprintf("%d", p.BoxesPerCarton)
	}},
	{key: "stock_qty", label: "Stock", value: func(p *services.MedicineListItem) string {
		return services.StockText(p.StockQty)
	}},
}

func productEditFieldByKey(key string) (productEditField, bool) {
	for _, f := range productEditFields {
		if f.key == key {
			return f, true
		}
	}
	return productEditField{}, false
}

// showProductEditMenu lists every editable value as its own button.
func (h *AdminHandler) showProductEditMenu(c tb.Context, product *services.MedicineListItem) error {
	ctx := context.Background()
	_ = h.fsm.SetActiveProduct(ctx, c.Sender().ID, services.ShortID(product.ID))

	short := services.ShortID(product.ID)
	orgShort := services.ShortID(product.CompanyID)

	markup := &tb.ReplyMarkup{}
	for _, f := range productEditFields {
		value := strings.TrimSpace(f.value(product))
		if value == "" {
			value = "not set"
		}
		inlineRow(markup, tb.Btn{
			Text: f.label + ": " + truncateLabel(value),
			Data: "prde:" + short + ":" + f.key,
		})
	}
	if product.PromotionStatus == services.PromotionDraft || product.PromotionStatus == services.PromotionRejected {
		if profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), product.CompanyID); err == nil &&
			profile.OrgType == services.OrgTypeImport {
			inlineRow(markup, tb.Btn{Text: "📨 Request approval", Data: "prde:" + short + ":request"})
		}
	}
	inlineRow(markup, tb.Btn{Text: "📄 Original text", Data: "prde:" + short + ":raw"})
	inlineRow(markup,
		tb.Btn{Text: "📷 Add product image", Data: "prd:" + short + ":img"},
		tb.Btn{Text: "🗑 Delete", Data: "prdd:" + short},
	)
	inlineRow(markup, tb.Btn{Text: "↩ Back to products", Data: "orgp:" + orgShort + ":list:0"})

	return c.Send(fmt.Sprintf("✏️ *%s*\n`%s` · %s\n\nChoose the field to change.",
		escapeMD(product.Name), short, services.ProductTypeLabel(product.ProductType)),
		markup, tb.ModeMarkdown)
}

// startProductEditField records which product field is being edited and asks
// for the new value.
func (h *AdminHandler) startProductEditField(c tb.Context, product *services.MedicineListItem, key string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	field, ok := productEditFieldByKey(key)
	if !ok {
		return c.Send("That field cannot be edited from here.")
	}

	data := map[string]string{
		"company_id":    product.CompanyID,
		"product_id":    product.ID,
		"product_short": services.ShortID(product.ID),
		"field":         field.key,
	}
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductEditField, data, 0); err != nil {
		return c.Send("❌ Could not start editing: " + err.Error())
	}
	return h.promptProductEditField(c, ctx, userID, &services.FSMState{
		State: fsm.StateProductEditField, Data: data,
	})
}

// promptProductEditField re-asks the field question for the current session.
func (h *AdminHandler) promptProductEditField(c tb.Context, ctx context.Context, userID int64, state *services.FSMState) error {
	field, ok := productEditFieldByKey(state.Data["field"])
	if !ok {
		h.fsm.ClearState(ctx, userID)
		return c.Send("That edit expired. Open the product again.")
	}
	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Could not load that product.")
	}

	current := strings.TrimSpace(field.value(product))
	if current == "" {
		current = "_not set_"
	} else {
		current = escapeMD(current)
	}
	msg := fmt.Sprintf("✏️ *%s — %s*\n\nCurrent: %s\n\nSend the new value.\n"+
		"Send `-` to clear it, or `cancel` to stop.", escapeMD(product.Name), field.label, current)
	if field.key == "product_type" {
		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: services.ProductTypeLabel(services.ProductTypeMedicine), Data: "ptype:" + services.ProductTypeMedicine},
			tb.Btn{Text: services.ProductTypeLabel(services.ProductTypeEquipment), Data: "ptype:" + services.ProductTypeEquipment},
			tb.Btn{Text: services.ProductTypeLabel(services.ProductTypeGeneral), Data: "ptype:" + services.ProductTypeGeneral},
		)
		return c.Send(msg+"\n\nTap a type or type it.", markup, tb.ModeMarkdown)
	}
	return c.Send(msg, adminPromptKeyboard(""), tb.ModeMarkdown)
}

// handleProductEditFieldStep applies one typed value to the product named in
// the session, then recomputes the display name if a name part changed.
func (h *AdminHandler) handleProductEditFieldStep(c tb.Context, ctx context.Context, text string) error {
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("That edit expired. Open the product again.")
	}
	field, ok := productEditFieldByKey(state.Data["field"])
	if !ok || state.Data["product_short"] == "" {
		h.fsm.ClearState(ctx, userID)
		return c.Send("That edit expired. Open the product again.")
	}

	trimmed := strings.TrimSpace(text)
	if strings.EqualFold(trimmed, "cancel") {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled. Nothing was changed.")
	}

	value := trimmed
	if isSkipToken(trimmed) {
		value = ""
	}
	if value != "" {
		if _, err := validateProductEditValue(field.key, value); err != nil {
			return c.Send("❌ " + err.Error())
		}
	}

	var before *services.MedicineListItem
	if b, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"]); err == nil {
		before = b
	}

	if err := h.applyProductEdit(ctx, userID, state, field.key, value); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			h.fsm.ClearState(ctx, userID)
			return c.Send("That product no longer exists.")
		}
		return c.Send("❌ Could not save " + field.label + ": " + err.Error())
	}

	h.fsm.ClearState(ctx, userID)
	if err := c.Send("✅ " + field.label + " updated."); err != nil {
		return err
	}
	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
	if err != nil {
		return nil
	}
	if h.importer != nil {
		if profile, err := h.supabase.FindImporterForChat(ctx, userID); err == nil && profile != nil {
			if before != nil {
				oldValue := field.value(before)
				newValue := field.value(product)
				if strings.TrimSpace(oldValue) != strings.TrimSpace(newValue) {
					stateNote := ""
					if before.PromotionStatus == services.PromotionApproved &&
						product.PromotionStatus == services.PromotionSubmitted {
						stateNote = " — returned to review"
					}
					h.notifyAdminPromotion(fmt.Sprintf("✏️ *%s* changed *%s* on *%s*: %s → %s%s",
						escapeMD(profile.Name), escapeMD(field.label), escapeMD(product.Name),
						escapeMD(oldValue), escapeMD(newValue), stateNote),
						services.ShortID(product.ID))
				}
			}
			return h.importer.showProduct(c, profile, services.ShortID(product.ID))
		}
	}
	return h.showProductEditMenu(c, product)
}

// validateProductEditValue checks the fields the service would reject, with a
// message that names the field.
func validateProductEditValue(key, value string) (string, error) {
	switch key {
	case "name":
		v := strings.TrimSpace(value)
		if v == "" {
			return "", fmt.Errorf("name cannot be empty")
		}
		if utf8.RuneCountInString(v) > 200 {
			return "", fmt.Errorf("name is too long (max 200 characters)")
		}
		return v, nil
	case "product_type":
		if !services.ValidProductType(strings.ToLower(value)) {
			return "", fmt.Errorf("type must be medicine, equipment or general")
		}
		return strings.ToLower(value), nil
	case "dosage_form":
		lower := strings.ToLower(value)
		for _, opt := range services.DosageFormOptions() {
			if lower == opt {
				return lower, nil
			}
		}
		return "", fmt.Errorf("form must be one of: %s", strings.Join(services.DosageFormOptions(), ", "))
	case "expiry_date":
		if _, err := services.ParseDate(value); err != nil {
			return "", fmt.Errorf("expiry must be a date like 2027-06-30")
		}
		return value, nil
	case "price", "bulk_price":
		n, ok := parseStrictNumber(value)
		if !ok || n < 0 {
			return "", fmt.Errorf("%s must be a non-negative number", key)
		}
		return strconv.FormatFloat(n, 'f', -1, 64), nil
	case "stock_qty", "bulk_min_qty", "units_per_box", "boxes_per_carton":
		n, ok := parseStrictNumber(value)
		if !ok || n < 0 || n != float64(int(n)) {
			return "", fmt.Errorf("%s must be a whole number", key)
		}
		return fmt.Sprintf("%d", int(n)), nil
	}
	if utf8.RuneCountInString(value) > 300 {
		return "", fmt.Errorf("that is too long (max 300 characters)")
	}
	return value, nil
}

// applyProductEdit writes one field, together with a recomposed name when the
// change affects how the product is displayed.
func (h *AdminHandler) applyProductEdit(ctx context.Context, userID int64, state *services.FSMState, key, value string) error {
	product, err := h.supabase.ProductByShortID(ctx, h.authz.WorkspaceID(ctx, userID), state.Data["product_short"])
	if err != nil {
		return err
	}

	updates := map[string]string{key: value}
	switch key {
	case "product_type", "brand", "generic_name", "equipment_name", "strength":
		productType := product.ProductType
		if key == "product_type" {
			productType = value
		}
		brand, generic, equipment, strength := product.Brand, product.GenericName, product.EquipmentName, product.Strength
		switch key {
		case "brand":
			brand = value
		case "generic_name":
			generic = value
		case "equipment_name":
			equipment = value
		case "strength":
			strength = value
		}
		name := services.ComposeProductName(productType, brand, generic, equipment, strength)
		if name == "" || name == "Unnamed product" {
			return fmt.Errorf("that would leave the product without a name")
		}
		updates["name"] = name
	}

	if raw, err := h.supabase.ProductRawText(ctx, product.ID); err == nil && strings.TrimSpace(raw) != "" {
		patched := services.PatchRawField(raw, key, value)
		if name, ok := updates["name"]; ok {
			patched = services.PatchRawField(patched, "name", name)
		}
		if patched != raw && utf8.RuneCountInString(patched) <= maxRawBlockChars {
			updates["raw_text"] = patched
		}
	}

	_, err = h.supabase.UpdateProduct(ctx, product.CompanyID, product.ID, userID, updates)
	return err
}

// confirmProductDelete asks before removing a catalogue row.
func (h *AdminHandler) confirmProductDelete(c tb.Context, product *services.MedicineListItem) error {
	short := services.ShortID(product.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "🗑 Yes, delete", Data: "prdd:" + short + ":yes"},
		tb.Btn{Text: "Cancel", Data: "prdd:" + short + ":no"},
	)
	return c.Send(fmt.Sprintf("Are you sure you want to delete *%s*?", escapeMD(product.Name)),
		markup, tb.ModeMarkdown)
}

// deleteProduct removes the row first, then the photo objects it named.
func (h *AdminHandler) deleteProduct(c tb.Context, product *services.MedicineListItem) error {
	ctx := context.Background()
	userID := c.Sender().ID

	keys, _ := h.supabase.ProductMediaKeys(ctx, product.ID)
	if err := h.supabase.DeleteProduct(ctx, product.CompanyID, product.ID, userID); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("That product no longer exists.")
		}
		return c.Send("❌ " + err.Error())
	}
	if h.r2 != nil {
		for _, key := range keys {
			_ = h.r2.Delete(ctx, key)
		}
	}

	if err := c.Send(fmt.Sprintf("🗑 *%s* deleted.", escapeMD(product.Name)), tb.ModeMarkdown); err != nil {
		return err
	}
	comp, err := h.supabase.GetCompanyByID(ctx, h.workspaceID(c), product.CompanyID)
	if err != nil {
		return c.Send("Open the organisation to see the rest of the catalogue.")
	}
	return h.showOrgProductsList(c, comp, 0)
}

// handleOrgProductsCallback serves the `orgp:` buttons: the menu, the new
// choice, the import note and the edit grid.
func (h *AdminHandler) handleOrgProductsCallback(c tb.Context, data string) error {
	ctx := context.Background()
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), parts[1])
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	action := ""
	if len(parts) > 2 {
		action = parts[2]
	}

	switch {
	case action == "new":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startProductCreate(c, services.ShortID(comp.ID))
	case action == "paste":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.startProductPaste(c, comp)
	case action == "view":
		offset := 0
		if len(parts) > 3 {
			offset = services.ParseIntDefault(parts[3], 0)
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgProductCatalogue(c, comp, offset)
	case action == "import":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgImport(c, comp)
	case action == "request":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.requestAllPromotions(c, comp)
	case action == "nudge":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		if err := h.sendImporterNudge(ctx, h.workspaceID(c), comp.ID, c.Sender().ID, true); err != nil {
			return c.Send("Could not nudge: " + err.Error())
		}
		return c.Send(fmt.Sprintf("🔔 Nudge sent to *%s*.", escapeMD(comp.Name)), tb.ModeMarkdown)
	case action == "list":
		offset := 0
		if len(parts) > 3 {
			offset = services.ParseIntDefault(parts[3], 0)
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgProductsList(c, comp, offset)
	default:
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showOrgProductsMenu(c, comp)
	}
}

// orgpc starts the manual builder for an organisation by short id.
func (h *AdminHandler) handleOrgProductCreateCallback(c tb.Context, data string) error {
	short := strings.TrimPrefix(data, "orgpc:")
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.startProductCreate(c, short)
}

// handleProductEditCallback serves `prde:<short>:<menu|field>`.
func (h *AdminHandler) handleProductEditCallback(c tb.Context, data string) error {
	ctx := context.Background()
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), parts[1])
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Product not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	action := "menu"
	if len(parts) > 2 {
		action = parts[2]
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	if action == "menu" || action == "" {
		return h.showProductEditMenu(c, product)
	}
	if action == "raw" {
		return h.showProductRaw(c, product)
	}
	if action == "request" {
		return h.requestProductPromotion(c, product)
	}
	return h.startProductEditField(c, product, action)
}

// handleProductDeleteCallback serves `prdd:<short>[:yes|no]`.
func (h *AdminHandler) handleProductDeleteCallback(c tb.Context, data string) error {
	ctx := context.Background()
	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), parts[1])
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Product not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	action := ""
	if len(parts) > 2 {
		action = parts[2]
	}
	switch action {
	case "":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.confirmProductDelete(c, product)
	case "yes":
		if err := c.Respond(&tb.CallbackResponse{Text: "Deleting…"}); err != nil {
			return err
		}
		return h.deleteProduct(c, product)
	case "no":
		if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
			return err
		}
		return h.showProductEditMenu(c, product)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
}

// showProductPhotoPrompt sets the active product and asks for the image, so the
// generic media router knows where to put it.
func (h *AdminHandler) showProductPhotoPrompt(c tb.Context, product *services.MedicineListItem) error {
	ctx := context.Background()
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(product.CompanyID))
	_ = h.fsm.SetActiveProduct(ctx, c.Sender().ID, services.ShortID(product.ID))

	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "prde:" + services.ShortID(product.ID) + ":menu"})
	return c.Send(fmt.Sprintf("📷 *Add product image — %s*\n\nAttach a JPG or PNG to your next message.",
		escapeMD(product.Name)), markup, tb.ModeMarkdown)
}
