package handlers

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

type productField struct {
	key     string
	label   string
	example string
	choice  []string
	aliases []string
}

var productCreateFields = []productField{
	{key: "name", label: "Name", example: "Panadol 500mg", aliases: []string{"product name", "item name"}},
	{key: "brand", label: "Brand", example: "Panadol", aliases: []string{"brand name"}},
	{key: "generic_name", label: "Generic", example: "Paracetamol", aliases: []string{"generic name"}},
	{key: "strength", label: "Strength", example: "500mg", aliases: []string{"dose", "dosage"}},
	{key: "dosage_form", label: "Form", example: "tablet", choice: services.DosageFormOptions(), aliases: []string{"dosage form"}},
	{key: "equipment_info", label: "Model/Spec", example: "Non-contact infrared", aliases: []string{"model", "spec", "specification", "equipment description", "info"}},
	{key: "price", label: "Price", example: "12.50 ETB", aliases: []string{"unit price", "price etb"}},
	{key: "stock", label: "Stock", example: "300", aliases: []string{"stock quantity", "qty", "quantity"}},
	{key: "units_per_box", label: "Units per box", example: "20", aliases: []string{"units/box", "units per pack"}},
	{key: "boxes_per_carton", label: "Boxes per carton", example: "10", aliases: []string{"boxes/carton"}},
	{key: "pack_size", label: "Pack size", example: "10 x 20", aliases: []string{"pack", "ctn", "carton"}},
	{key: "expiry", label: "Expiry", example: "06/2027", aliases: []string{"exp", "expiry date"}},
	{key: "manufacturer", label: "Manufacturer", example: "GSK", aliases: []string{"mfg", "made by"}},
	{key: "origin_country", label: "Origin", example: "India", aliases: []string{"origin country", "manufactured in", "country"}},
	{key: "notes", label: "Notes", example: "Store below 25°C", aliases: []string{"note", "description"}},
}

type productQuestion struct {
	key      string
	title    string
	fields   []string
	optional bool
}

const productReviewStep = 5

func productQuestions(productType string) []productQuestion {
	if productWizardType(productType) == services.ProductTypeEquipment {
		return []productQuestion{
			{key: "type", title: "Product type"},
			{key: "identity", title: "Identity", fields: []string{"name", "brand", "equipment_info"}},
			{key: "commercial", title: "Price and stock", fields: []string{"price", "stock"}, optional: true},
			{key: "packaging", title: "Packaging", fields: []string{"units_per_box", "boxes_per_carton", "pack_size"}, optional: true},
			{key: "details", title: "Details", fields: []string{"manufacturer", "origin_country", "notes"}, optional: true},
			{key: "review", title: "Review"},
		}
	}
	return []productQuestion{
		{key: "type", title: "Product type"},
		{key: "identity", title: "Identity", fields: []string{"name", "brand", "generic_name", "strength", "dosage_form"}},
		{key: "commercial", title: "Price and stock", fields: []string{"price", "stock"}, optional: true},
		{key: "packaging", title: "Packaging", fields: []string{"units_per_box", "boxes_per_carton", "pack_size"}, optional: true},
		{key: "details", title: "Details", fields: []string{"expiry", "manufacturer", "origin_country", "notes"}, optional: true},
		{key: "review", title: "Review"},
	}
}

func productQuestionAt(productType string, step int) productQuestion {
	questions := productQuestions(productType)
	if step < 0 || step >= len(questions) {
		return questions[0]
	}
	return questions[step]
}

func productQuestionIndex(productType, key string) int {
	for i, q := range productQuestions(productType) {
		if q.key == key {
			return i
		}
	}
	return -1
}

func productFieldByKey(key string) (productField, bool) {
	for _, f := range productCreateFields {
		if f.key == key {
			return f, true
		}
	}
	return productField{}, false
}

func productQuestionFields(q productQuestion) []productField {
	fields := make([]productField, 0, len(q.fields))
	for _, key := range q.fields {
		if f, ok := productFieldByKey(key); ok {
			fields = append(fields, f)
		}
	}
	return fields
}

func productQuestionLabels(q productQuestion) []string {
	fields := productQuestionFields(q)
	labels := make([]string, 0, len(fields))
	for _, f := range fields {
		labels = append(labels, f.label)
	}
	return labels
}

func (h *AdminHandler) handleProductNewCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/product new <org>`\n\n" +
			"An org is a short id, a full id, an invite code, or a name prefix.\n" +
			"Example: `/product new acme`\n\n" +
			"The builder asks for the type, identity, price and stock, packaging and details.")
	}
	return h.startProductCreate(c, a[0])
}

func (h *AdminHandler) startProductCreate(c tb.Context, orgRef string) error {
	return h.startProductCreateFor(c, orgRef, "")
}

func (h *AdminHandler) startProductCreateFor(c tb.Context, orgRef, promotionStatus string) error {
	ctx := context.Background()
	h.clearLicenceUploadState(ctx, c.Sender().ID)
	comp, err := h.resolveCompanyForInput(c, ctx, orgRef)
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %s", err.Error()))
	}

	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))

	data := map[string]string{
		"company_id": comp.ID,
		"org_short":  services.ShortID(comp.ID),
	}
	if promotionStatus != "" {
		data["promotion_status"] = promotionStatus
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateProductCreate, data, 0); err != nil {
		return c.Send("❌ Could not start the product builder: " + err.Error())
	}
	state := &services.FSMState{State: fsm.StateProductCreate, Data: data, Step: 0}
	return c.Send(fmt.Sprintf("📦 *Create product for %s*\n\n%s",
		escapeMD(comp.Name), productQuestionPrompt("", 0)),
		productQuestionKeyboard(state), tb.ModeMarkdown)
}

func (h *AdminHandler) renderNewProductOrgPicker(c tb.Context, offset int) error {
	page, err := h.supabase.FindCompanies(context.Background(), services.CompanyQuery{
		WorkspaceID: h.workspaceID(c),
		Offset:      offset,
		Limit:       callbackPageSize,
	})
	if err != nil {
		return Screen{Text: "❌ Could not load organisations.", Markup: errorButtons(dashNewProduct)}.Send(c)
	}
	if page.Empty() {
		return Screen{
			Text:   "📦 *No organisations yet.*\n\nCreate one first, then add products to it.",
			Markup: onboardingButtons(),
		}.Send(c)
	}

	markup := &tb.ReplyMarkup{}
	for _, o := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: orgButtonLabel(o),
			Data: "npo:" + services.ShortID(o.ID),
		})
	}

	var nav []tb.Btn
	if page.HasPrev() {
		prev := page.Offset - page.Limit
		if prev < 0 {
			prev = 0
		}
		nav = append(nav, tb.Btn{Text: "◀️", Data: fmt.Sprintf("np:%d", prev)})
	}
	if page.HasNext() {
		nav = append(nav, tb.Btn{Text: "▶️", Data: fmt.Sprintf("np:%d", page.NextOffset())})
	}
	if len(nav) > 0 {
		inlineRow(markup, nav...)
	}
	inlineRow(markup, backRow()...)

	return Screen{
		Text: fmt.Sprintf("📦 *New product* — %s\n\nWhich organisation is the product for?",
			PageHint(page)),
		Markup: markup,
	}.Send(c)
}

func (h *AdminHandler) handleNewProductCallback(c tb.Context, data string) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	if strings.HasPrefix(data, "npo:") {
		return h.startProductCreate(c, strings.TrimPrefix(data, "npo:"))
	}
	offset := services.ParseIntDefault(strings.TrimPrefix(data, "np:"), 0)
	return h.renderNewProductOrgPicker(c, offset)
}

func (h *AdminHandler) handleProductCancelCallback(c tb.Context, data string) error {
	short := strings.TrimPrefix(data, "prodcancel:")
	ctx := context.Background()
	h.fsm.ClearState(ctx, c.Sender().ID)
	if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
		return err
	}
	if short == "" {
		return h.renderDashboard(c)
	}
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if err != nil {
		return h.renderDashboard(c)
	}
	return h.showOrgProductsMenu(c, comp)
}

func (h *AdminHandler) handleProductCreateStep(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The product session expired. Send `/product new <org>` to start again.")
	}
	if state.Data["company_id"] == "" {
		h.fsm.ClearState(ctx, userID)
		return c.Send("❌ This session has no organisation attached. Start again with `/product new <org>`.")
	}

	trimmed := strings.TrimSpace(text)
	if strings.EqualFold(trimmed, "cancel") {
		return h.cancelProductCreate(c, ctx, userID, state)
	}

	step := state.Step
	if step < 0 || step > productReviewStep {
		return h.showProductReview(c, ctx, userID, state)
	}
	if productWizardType(state.Data["product_type"]) == "" && step != 0 {
		return h.showProductQuestion(c, ctx, userID, state, 0)
	}

	q := productQuestionAt(state.Data["product_type"], step)
	if q.key == "type" {
		productType := productWizardType(trimmed)
		if productType == "" {
			return c.Send("❌ Choose *Medicine* or *Equipment*.",
				productQuestionKeyboard(state), tb.ModeMarkdown)
		}
		state.Data["product_type"] = productType
		return h.advanceProductCreate(c, ctx, userID, state, step)
	}
	if q.key == "review" {
		return h.showProductReview(c, ctx, userID, state)
	}

	if strings.EqualFold(trimmed, "done") {
		if !productHasIdentity(state.Data) {
			return h.showProductQuestionNotice(c, ctx, userID, state, 1,
				productIdentityNotice(state.Data["product_type"]))
		}
		return h.showProductReview(c, ctx, userID, state)
	}

	if isSkipToken(trimmed) {
		if !q.optional {
			return c.Send("❌ This step is required.\n\n"+productQuestionPrompt(state.Data["product_type"], step),
				productQuestionKeyboard(state), tb.ModeMarkdown)
		}
		return h.advanceProductCreate(c, ctx, userID, state, step)
	}

	if err := applyProductGroupAnswer(state.Data, q, trimmed); err != nil {
		return c.Send("❌ "+err.Error()+"\n\n"+productQuestionPrompt(state.Data["product_type"], step),
			productQuestionKeyboard(state), tb.ModeMarkdown)
	}
	return h.advanceProductCreate(c, ctx, userID, state, step)
}

func (h *AdminHandler) cancelProductCreate(c tb.Context, ctx context.Context, userID int64, state *services.FSMState) error {
	orgShort := ""
	if state != nil {
		orgShort = state.Data["org_short"]
	}
	h.fsm.ClearState(ctx, userID)
	if orgShort == "" {
		return c.Send("Cancelled. No product was created.")
	}
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), orgShort)
	if err != nil {
		return c.Send("Cancelled. No product was created.")
	}
	return h.showOrgProductsMenu(c, comp)
}

func (h *AdminHandler) advanceProductCreate(c tb.Context, ctx context.Context, userID int64, state *services.FSMState, step int) error {
	if state.Data["review_return"] == "1" {
		return h.showProductReview(c, ctx, userID, state)
	}
	questions := productQuestions(state.Data["product_type"])
	next := step + 1
	if next >= len(questions)-1 {
		return h.showProductReview(c, ctx, userID, state)
	}
	return h.showProductQuestion(c, ctx, userID, state, next)
}

func (h *AdminHandler) showProductQuestion(c tb.Context, ctx context.Context, userID int64, state *services.FSMState, step int) error {
	return h.showProductQuestionNotice(c, ctx, userID, state, step, "")
}

func (h *AdminHandler) showProductQuestionNotice(c tb.Context, ctx context.Context, userID int64, state *services.FSMState, step int, notice string) error {
	questions := productQuestions(state.Data["product_type"])
	if productWizardType(state.Data["product_type"]) == "" {
		step = 0
	}
	if step >= len(questions)-1 {
		return h.showProductReview(c, ctx, userID, state)
	}
	state.State = fsm.StateProductCreate
	state.Step = step
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductCreate, state.Data, step); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}
	text := productQuestionPrompt(state.Data["product_type"], step)
	if notice != "" {
		text = "❌ " + notice + "\n\n" + text
	}
	next := &services.FSMState{State: fsm.StateProductCreate, Data: state.Data, Step: step}
	return c.Send(text, productQuestionKeyboard(next), tb.ModeMarkdown)
}

func (h *AdminHandler) showProductReview(c tb.Context, ctx context.Context, userID int64, state *services.FSMState) error {
	delete(state.Data, "review_return")
	if productWizardType(state.Data["product_type"]) == "" {
		return h.showProductQuestion(c, ctx, userID, state, 0)
	}
	if !productHasIdentity(state.Data) {
		return h.showProductQuestionNotice(c, ctx, userID, state, 1,
			productIdentityNotice(state.Data["product_type"]))
	}
	state.State = fsm.StateProductReview
	state.Step = productReviewStep
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductReview, state.Data, productReviewStep); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}
	return c.Send(productReviewText(state.Data), productReviewMarkup(), tb.ModeMarkdown)
}

func (h *AdminHandler) finishProductCreate(c tb.Context, ctx context.Context, userID int64) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The product session expired before it could be saved.")
	}
	d := state.Data
	productType := productWizardType(d["product_type"])
	if productType == "" {
		return h.showProductQuestion(c, ctx, userID, state, 0)
	}
	if !productHasIdentity(d) {
		return h.showProductQuestionNotice(c, ctx, userID, state, 1,
			productIdentityNotice(d["product_type"]))
	}

	var expiry *time.Time
	if raw := strings.TrimSpace(d["expiry"]); raw != "" {
		parsed, err := services.ParseExpiry(raw)
		if err != nil {
			return c.Send("❌ Expiry must be a date like 06/2027 or 2027-06-30.")
		}
		expiry = &parsed
	}

	equipmentName := ""
	if productType == services.ProductTypeEquipment {
		equipmentName = strings.TrimSpace(d["name"])
		if equipmentName == "" {
			equipmentName = strings.TrimSpace(d["equipment_name"])
		}
	}
	name := productDisplayName(d)
	if utf8.RuneCountInString(name) > 200 {
		return c.Send("❌ Product name is too long (max 200 characters).")
	}
	in := services.NewProduct{
		CompanyID:       d["company_id"],
		Name:            name,
		ProductType:     productType,
		GenericName:     d["generic_name"],
		EquipmentName:   equipmentName,
		Brand:           d["brand"],
		Strength:        d["strength"],
		DosageForm:      strings.ToLower(d["dosage_form"]),
		EquipmentInfo:   d["equipment_info"],
		Manufacturer:    d["manufacturer"],
		PackSize:        d["pack_size"],
		OriginCountry:   d["origin_country"],
		ExpiryDate:      expiry,
		Notes:           d["notes"],
		Price:           services.ParsePrice(d["price"]),
		UnitsPerBox:     services.ParseIntDefault(d["units_per_box"], 0),
		BoxesPerCarton:  services.ParseIntDefault(d["boxes_per_carton"], 0),
		StockQty:        services.ParseIntDefault(d["stock"], 0),
		PromotionStatus: d["promotion_status"],
	}

	created, err := h.supabase.CreateProduct(ctx, in, userID)
	if err != nil {
		return c.Send("❌ Could not create the product: " + err.Error())
	}

	orgShort := d["org_short"]
	productShort := services.ShortID(created.ID)
	_ = h.fsm.SetActiveOrg(ctx, userID, orgShort)
	_ = h.fsm.SetActiveProduct(ctx, userID, productShort)

	d["product_short"] = productShort
	d["product_name"] = created.Name
	if err := h.fsm.SetState(ctx, userID, fsm.StateProductImage, d, 0); err != nil {
		h.fsm.ClearState(ctx, userID)
		return h.sendProductCreated(c, created, orgShort)
	}
	return h.promptProductImage(c, created.Name)
}

func (h *AdminHandler) promptProductImage(c tb.Context, productName string) error {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "⏭️ Done", Data: "prodimg:skip"})
	return c.Send(fmt.Sprintf("📷 *Product image — %s*\n\nAttach a JPG or PNG, or tap Done.",
		escapeMD(productName)), markup, tb.ModeMarkdown)
}

func (h *AdminHandler) handleProductImageText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductImage {
		return c.Send("That product image step has expired. Open the product and use Add product image.")
	}
	trimmed := strings.TrimSpace(text)
	if isSkipToken(trimmed) || strings.EqualFold(trimmed, "done") {
		return h.finishProductImage(c, ctx, userID)
	}
	return h.promptProductImage(c, state.Data["product_name"])
}

func (h *AdminHandler) handleProductImageSkipCallback(c tb.Context) error {
	if err := c.Respond(&tb.CallbackResponse{Text: "Done"}); err != nil {
		return err
	}
	return h.finishProductImage(c, context.Background(), c.Sender().ID)
}

func (h *AdminHandler) finishProductImage(c tb.Context, ctx context.Context, userID int64) error {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductImage {
		return c.Send("That product image step has expired. Open the product from Edit products.")
	}
	productShort := state.Data["product_short"]
	orgShort := state.Data["org_short"]
	h.fsm.ClearState(ctx, userID)

	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), productShort)
	if err != nil {
		return c.Send("✅ Product saved. Open Products to finish editing it.",
			nextStepHint("📦 Products", "orgp:"+orgShort), tb.ModeMarkdown)
	}
	return h.sendProductCreated(c, product, orgShort)
}

func (h *AdminHandler) sendProductCreated(c tb.Context, created *services.MedicineListItem, orgShort string) error {
	productShort := services.ShortID(created.ID)
	if h.importer != nil {
		if profile, err := h.supabase.FindImporterForChat(context.Background(), c.Sender().ID); err == nil &&
			profile != nil && profile.ID == created.CompanyID {
			h.notifyAdminPromotion(fmt.Sprintf("📨 *%s* submitted *%s* for promotion.",
				escapeMD(profile.Name), escapeMD(created.Name)), productShort)
			if err := c.Send("✅ Submitted for review: *"+escapeMD(created.Name)+"*", tb.ModeMarkdown); err != nil {
				return err
			}
			return h.importer.showProduct(c, profile, productShort)
		}
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "➕ Add another", Data: "orgpc:" + orgShort},
		tb.Btn{Text: "📷 Add product image", Data: "prd:" + productShort + ":img"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📦 Products", Data: "orgp:" + orgShort},
		homeButton(),
	)

	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ Created *%s*\nID: `%s`\nType: %s",
		escapeMD(created.Name), productShort, services.ProductTypeLabel(created.ProductType))
	for _, r := range []struct{ label, value string }{
		{"Generic", created.GenericName},
		{"Equipment", created.EquipmentName},
		{"Brand", created.Brand},
		{"Strength", created.Strength},
		{"Form", created.DosageForm},
		{"Info", created.EquipmentInfo},
		{"Manufacturer", created.Manufacturer},
		{"Pack size", created.PackSize},
		{"Origin", created.OriginCountry},
		{"Notes", created.Notes},
		{"Price", services.PriceText(created.Price)},
		{"Stock", services.StockText(created.StockQty)},
	} {
		if v := strings.TrimSpace(r.value); v != "" {
			fmt.Fprintf(&sb, "\n%s: %s", r.label, escapeMD(truncateRunes(v, 100)))
		}
	}
	if created.UnitsPerBox > 0 || created.BoxesPerCarton > 0 {
		fmt.Fprintf(&sb, "\nPackaging: %d per box · %d boxes per carton",
			created.UnitsPerBox, created.BoxesPerCarton)
	}
	if created.ExpiryDate != nil {
		fmt.Fprintf(&sb, "\nExpiry: %s", created.ExpiryDate.Format("2006-01-02"))
	}
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

func normalizeProductCreateType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || !services.ValidProductType(value) {
		return services.ProductTypeGeneral
	}
	return value
}

func productWizardType(value string) string {
	value = normalizeProductCreateType(value)
	if value == services.ProductTypeMedicine || value == services.ProductTypeEquipment {
		return value
	}
	return ""
}

func productHasIdentity(d map[string]string) bool {
	for _, key := range []string{"name", "generic_name", "brand", "equipment_name"} {
		if strings.TrimSpace(d[key]) != "" {
			return true
		}
	}
	return false
}

func productIdentityNotice(productType string) string {
	if productWizardType(productType) == services.ProductTypeEquipment {
		return "Add at least one of Name or Brand."
	}
	return "Add at least one of Name, Generic, or Brand."
}

func productDisplayName(d map[string]string) string {
	if name := strings.TrimSpace(d["name"]); name != "" {
		return name
	}
	productType := normalizeProductCreateType(d["product_type"])
	if productType == services.ProductTypeEquipment {
		equipmentName := strings.TrimSpace(d["equipment_name"])
		return services.ComposeProductName(productType, d["brand"], "", equipmentName, "")
	}
	name := services.ComposeProductName(productType, d["brand"], d["generic_name"], "", d["strength"])
	if name == "Unnamed product" {
		name = strings.TrimSpace(d["equipment_name"])
	}
	return name
}

func productQuestionPrompt(productType string, step int) string {
	questions := productQuestions(productType)
	q := productQuestionAt(productType, step)
	var b strings.Builder
	fmt.Fprintf(&b, "*Step %d of %d — %s*", step+1, len(questions), q.title)

	if q.key == "type" {
		b.WriteString("\n\nChoose *Medicine* or *Equipment*. This step is required.")
		return b.String()
	}
	if q.key == "review" {
		b.WriteString("\n\nUse the buttons below to edit or save.")
		return b.String()
	}

	b.WriteString("\n\nSend fields as `Label: value` lines in any order:")
	for _, f := range productQuestionFields(q) {
		fmt.Fprintf(&b, "\n• *%s*: `%s`", f.label, f.example)
	}
	b.WriteString("\n\nOr send all values in one line separated by `|`, in this order.")
	b.WriteString("\nUse `-` to clear a field.")
	if q.key == "identity" {
		if productWizardType(productType) == services.ProductTypeEquipment {
			b.WriteString("\nAt least one of Name or Brand is required.")
		} else {
			b.WriteString("\nAt least one of Name, Generic, or Brand is required.")
		}
	}
	if q.optional {
		b.WriteString("\nSend `skip` to leave this step empty, or `done` to review.")
	} else {
		b.WriteString("\nSend `done` to review when this step is complete.")
	}
	b.WriteString("\nSend `cancel` to stop.")
	return b.String()
}

func productQuestionKeyboard(state *services.FSMState) *tb.ReplyMarkup {
	if state == nil {
		return adminPromptKeyboard("")
	}
	if state.State == fsm.StateProductReview {
		return productReviewMarkup()
	}
	questions := productQuestions(state.Data["product_type"])
	if state.Step < 0 || state.Step >= len(questions) {
		return productPromptKeyboard(state, false)
	}
	q := questions[state.Step]
	switch q.key {
	case "type":
		markup := &tb.ReplyMarkup{}
		inlineRow(markup,
			tb.Btn{Text: "💊 Medicine", Data: "ptype:medicine:0"},
			tb.Btn{Text: "🩺 Equipment", Data: "ptype:equipment:0"},
		)
		inlineRow(markup, tb.Btn{Text: "❌ Cancel", Data: productCancelData(state)})
		return markup
	case "review":
		return productReviewMarkup()
	}
	return productPromptKeyboard(state, q.optional)
}

func productCancelData(state *services.FSMState) string {
	if state != nil && state.Data["org_short"] != "" {
		return "prodcancel:" + state.Data["org_short"]
	}
	return cbAdminCancel
}

func productPromptKeyboard(state *services.FSMState, optional bool) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	row := make([]tb.Btn, 0, 2)
	if optional {
		row = append(row, tb.Btn{Text: "⏭️ Skip", Data: fmt.Sprintf("prodskip:%d", state.Step)})
	}
	row = append(row, tb.Btn{Text: "❌ Cancel", Data: productCancelData(state)})
	inlineRow(m, row...)
	return m
}

func productReviewMarkup() *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✅ Save", Data: "prodreview:save"},
		tb.Btn{Text: "❌ Cancel", Data: "prodreview:cancel"},
	)
	inlineRow(markup,
		tb.Btn{Text: "✏️ Identity", Data: "prodreview:edit:identity"},
		tb.Btn{Text: "💵 Price/stock", Data: "prodreview:edit:commercial"},
	)
	inlineRow(markup,
		tb.Btn{Text: "📦 Packaging", Data: "prodreview:edit:packaging"},
		tb.Btn{Text: "📝 Details", Data: "prodreview:edit:details"},
	)
	return markup
}

func productReviewText(d map[string]string) string {
	productType := productWizardType(d["product_type"])
	var b strings.Builder
	fmt.Fprintf(&b, "📝 *Review product*\n\n")
	fmt.Fprintf(&b, "Type: *%s*\n", services.ProductTypeLabel(productType))
	fmt.Fprintf(&b, "Name: *%s*\n", escapeMD(productDisplayName(d)))
	value := func(key string) string {
		v := strings.TrimSpace(d[key])
		if v == "" {
			return "not set"
		}
		return escapeMD(truncateRunes(v, 100))
	}
	if productType == services.ProductTypeEquipment {
		fmt.Fprintf(&b, "Brand: %s\n", value("brand"))
		fmt.Fprintf(&b, "Model/Spec: %s\n", value("equipment_info"))
	} else {
		fmt.Fprintf(&b, "Brand: %s\n", value("brand"))
		fmt.Fprintf(&b, "Generic: %s\n", value("generic_name"))
		fmt.Fprintf(&b, "Strength: %s\n", value("strength"))
		fmt.Fprintf(&b, "Form: %s\n", value("dosage_form"))
	}
	if raw := strings.TrimSpace(d["price"]); raw != "" {
		price := services.PriceText(services.ParsePrice(raw))
		if price == "" {
			price = "0.00 ETB"
		}
		fmt.Fprintf(&b, "Price: %s\n", price)
	} else {
		fmt.Fprintf(&b, "Price: not set\n")
	}
	fmt.Fprintf(&b, "Stock: %s\n", value("stock"))
	fmt.Fprintf(&b, "Units per box: %s\n", value("units_per_box"))
	fmt.Fprintf(&b, "Boxes per carton: %s\n", value("boxes_per_carton"))
	fmt.Fprintf(&b, "Pack size: %s\n", value("pack_size"))
	if productType != services.ProductTypeEquipment {
		fmt.Fprintf(&b, "Expiry: %s\n", value("expiry"))
	}
	fmt.Fprintf(&b, "Manufacturer: %s\n", value("manufacturer"))
	fmt.Fprintf(&b, "Origin: %s\n", value("origin_country"))
	fmt.Fprintf(&b, "Notes: %s\n", value("notes"))
	b.WriteString("\nUse the buttons below to edit a group, save, or cancel.")
	return b.String()
}

func applyProductGroupAnswer(data map[string]string, q productQuestion, text string) error {
	updates, err := parseProductGroupAnswer(text, q)
	if err != nil {
		return err
	}
	if q.key == "identity" {
		merged := make(map[string]string, len(data)+len(updates))
		for key, value := range data {
			merged[key] = value
		}
		for key, value := range updates {
			merged[key] = value
		}
		if !productHasIdentity(merged) {
			return fmt.Errorf("%s", productIdentityNotice(data["product_type"]))
		}
	}
	for key, value := range updates {
		data[key] = value
	}
	return nil
}

func parseProductGroupAnswer(text string, q productQuestion) (map[string]string, error) {
	fields := productQuestionFields(q)
	if len(fields) == 0 {
		return nil, fmt.Errorf("this step has no fields")
	}
	updates := map[string]string{}
	labels := strings.Join(productQuestionLabels(q), ", ")

	if !strings.Contains(text, "\n") && strings.Contains(text, "|") {
		parts := strings.Split(text, "|")
		labeled := false
		for _, part := range parts {
			index := strings.Index(part, ":")
			if index < 0 {
				continue
			}
			if _, ok := productFieldForAnswer(q.fields, part[:index]); ok {
				labeled = true
				break
			}
		}
		if labeled {
			for _, part := range parts {
				index := strings.Index(part, ":")
				if index < 0 {
					return nil, fmt.Errorf("use `Label: value` on each part; accepted fields: %s", labels)
				}
				label := strings.TrimSpace(part[:index])
				field, ok := productFieldForAnswer(q.fields, label)
				if !ok {
					return nil, fmt.Errorf("unknown field %q; accepted fields: %s", label, labels)
				}
				value, err := normalizeProductGroupValue(field, part[index+1:])
				if err != nil {
					return nil, err
				}
				updates[field.key] = value
			}
			return updates, nil
		}
		if len(parts) != len(fields) {
			return nil, fmt.Errorf("expected %d values in this order: %s", len(fields), labels)
		}
		for i, part := range parts {
			value, err := normalizeProductGroupValue(fields[i], part)
			if err != nil {
				return nil, err
			}
			updates[fields[i].key] = value
		}
		return updates, nil
	}

	lines := strings.Split(text, "\n")
	nonEmpty := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	if len(nonEmpty) == 0 {
		return nil, fmt.Errorf("no values found; accepted fields: %s", labels)
	}
	if len(nonEmpty) == 1 && !strings.Contains(nonEmpty[0], ":") {
		value, err := normalizeProductGroupValue(fields[0], nonEmpty[0])
		if err != nil {
			return nil, err
		}
		updates[fields[0].key] = value
		return updates, nil
	}

	for _, line := range nonEmpty {
		index := strings.Index(line, ":")
		if index < 0 {
			return nil, fmt.Errorf("use `Label: value` on each line; accepted fields: %s", labels)
		}
		label := strings.TrimSpace(line[:index])
		field, ok := productFieldForAnswer(q.fields, label)
		if !ok {
			return nil, fmt.Errorf("unknown field %q; accepted fields: %s", label, labels)
		}
		value, err := normalizeProductGroupValue(field, line[index+1:])
		if err != nil {
			return nil, err
		}
		updates[field.key] = value
	}
	return updates, nil
}

func productFieldForAnswer(keys []string, label string) (productField, bool) {
	normalized := normalizeAnswerLabel(label)
	for _, key := range keys {
		f, ok := productFieldByKey(key)
		if !ok {
			continue
		}
		candidates := append([]string{f.label, f.key, strings.ReplaceAll(f.key, "_", " ")}, f.aliases...)
		for _, candidate := range candidates {
			if normalizeAnswerLabel(candidate) == normalized {
				return f, true
			}
		}
	}
	return productField{}, false
}

func normalizeAnswerLabel(label string) string {
	label = strings.Trim(label, "•*-` \t")
	label = strings.ToLower(strings.TrimSpace(label))
	if index := strings.Index(label, "("); index >= 0 {
		label = strings.TrimSpace(label[:index])
	}
	label = strings.ReplaceAll(label, "_", " ")
	return strings.Join(strings.Fields(label), " ")
}

func normalizeProductGroupValue(f productField, raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if isProductClearValue(value) {
		return "", nil
	}
	if value == "" {
		return "", nil
	}
	return validateProductFieldValue(f.key, value)
}

func isProductClearValue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "-", "—", "clear":
		return true
	}
	return false
}

func validateProductField(f productField, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", fmt.Errorf("%s cannot be empty", f.label)
	}
	return validateProductFieldValue(f.key, v)
}

func validateProductFieldValue(key, raw string) (string, error) {
	f, ok := productFieldByKey(key)
	if !ok {
		return "", fmt.Errorf("unknown field %q", key)
	}
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	if key == "name" && utf8.RuneCountInString(v) > 200 {
		return "", fmt.Errorf("%s is too long (max 200 characters)", f.label)
	}
	if utf8.RuneCountInString(v) > 300 {
		return "", fmt.Errorf("%s is too long (max 300 characters)", f.label)
	}

	switch key {
	case "price":
		n, ok := parseStrictNumber(v)
		if !ok {
			return "", fmt.Errorf("%s %q is not a number", f.label, v)
		}
		if n < 0 {
			return "", fmt.Errorf("%s must not be negative", f.label)
		}
		return strconv.FormatFloat(n, 'f', -1, 64), nil
	case "stock", "units_per_box", "boxes_per_carton":
		n, ok := parseStrictNumber(v)
		if !ok || n < 0 || n != float64(int(n)) {
			return "", fmt.Errorf("%s must be a whole number, got %q", f.label, v)
		}
		return strconv.Itoa(int(n)), nil
	case "expiry":
		parsed, err := services.ParseExpiry(v)
		if err != nil {
			return "", fmt.Errorf("expiry must be a date like 06/2027 or 2027-06-30, got %q", v)
		}
		return parsed.Format("2006-01-02"), nil
	case "dosage_form":
		lower := strings.ToLower(v)
		for _, opt := range f.choice {
			if lower == opt {
				return lower, nil
			}
		}
		return "", fmt.Errorf("%q is not a valid dosage form; use one of: %s",
			v, strings.Join(f.choice, ", "))
	}
	return v, nil
}

func parseStrictNumber(s string) (float64, bool) {
	v := strings.TrimSpace(s)
	lower := strings.ToLower(v)
	for _, prefix := range []string{"etb", "birr", "br"} {
		if strings.HasPrefix(lower, prefix) {
			v = strings.TrimSpace(v[len(prefix):])
			lower = strings.ToLower(v)
			break
		}
	}
	for _, suffix := range []string{"etb", "birr", "br"} {
		if strings.HasSuffix(lower, suffix) {
			v = strings.TrimSpace(v[:len(v)-len(suffix)])
			break
		}
	}
	v = strings.ReplaceAll(v, ",", "")
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func (h *AdminHandler) resolveCompanyForInput(c tb.Context, ctx context.Context, ref string) (*services.Company, error) {
	ws := h.workspaceID(c)
	if ws == "" {
		return nil, fmt.Errorf("no workspace")
	}
	comp, err := h.supabase.ResolveCompanyInWorkspace(ctx, ws, ref)
	if err == nil {
		return comp, nil
	}
	if ref == "" {
		return nil, fmt.Errorf("no organisation given")
	}

	found, searchErr := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: ws, Search: ref, Offset: 0, Limit: 1,
	})
	if searchErr != nil || found.Empty() {
		return nil, fmt.Errorf("no organisation matches %q. Use `/orgs` to see them.", ref)
	}
	return &services.Company{ID: found.Items[0].ID, Name: found.Items[0].Name}, nil
}

func escapeMD(s string) string {
	r := strings.NewReplacer("_", "\\_", "*", "\\*", "`", "\\`", "[", "\\[")
	return r.Replace(s)
}

func (h *AdminHandler) handleProductNewCallback(c tb.Context, data string) error {
	return h.startProductCreate(c, strings.TrimPrefix(data, "pnew:"))
}

func (h *AdminHandler) handleProductReviewCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	action := strings.TrimPrefix(data, "prodreview:")

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Respond(&tb.CallbackResponse{Text: "That review has expired.", ShowAlert: true})
	}
	if state.State != fsm.StateProductReview {
		return c.Respond(&tb.CallbackResponse{Text: "That review is no longer active.", ShowAlert: true})
	}

	switch action {
	case "save":
		if err := c.Respond(&tb.CallbackResponse{Text: "Saving"}); err != nil {
			return err
		}
		return h.finishProductCreate(c, ctx, userID)
	case "cancel":
		if err := c.Respond(&tb.CallbackResponse{Text: "Cancelled"}); err != nil {
			return err
		}
		return h.cancelProductCreate(c, ctx, userID, state)
	case "back":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showProductReview(c, ctx, userID, state)
	}

	if strings.HasPrefix(action, "edit:") {
		group := normalizeReviewGroup(strings.TrimPrefix(action, "edit:"))
		step := productQuestionIndex(state.Data["product_type"], group)
		if step <= 0 || step >= productReviewStep {
			return c.Respond(&tb.CallbackResponse{Text: "That group cannot be edited.", ShowAlert: true})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		state.Data["review_return"] = "1"
		return h.showProductQuestion(c, ctx, userID, state, step)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Nothing to update", ShowAlert: true})
}

func normalizeReviewGroup(group string) string {
	switch strings.ToLower(strings.TrimSpace(group)) {
	case "price", "stock", "price/stock", "price and stock":
		return "commercial"
	case "pack", "packaging", "units", "units per box", "boxes", "boxes per carton", "pack size":
		return "packaging"
	case "detail", "details", "expiry", "manufacturer", "origin", "notes":
		return "details"
	case "name", "identity", "generic", "generic name", "brand", "form", "dosage form", "strength", "model", "spec", "model/spec":
		return "identity"
	}
	return strings.ToLower(strings.TrimSpace(group))
}

func (h *AdminHandler) handleProductReviewText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductReview {
		return c.Send("That review has expired. Open Products to start again.")
	}
	trimmed := strings.TrimSpace(text)
	switch strings.ToLower(trimmed) {
	case "save", "done":
		return h.finishProductCreate(c, ctx, userID)
	case "cancel":
		return h.cancelProductCreate(c, ctx, userID, state)
	case "back":
		return h.showProductReview(c, ctx, userID, state)
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "edit ") {
		group := normalizeReviewGroup(strings.TrimPrefix(lower, "edit "))
		step := productQuestionIndex(state.Data["product_type"], group)
		if step > 0 && step < productReviewStep {
			state.Data["review_return"] = "1"
			return h.showProductQuestion(c, ctx, userID, state, step)
		}
	}
	return c.Send("Use the buttons below to edit a group, save, or cancel.",
		productReviewMarkup(), tb.ModeMarkdown)
}

func (h *AdminHandler) handleProductSkipCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	step := services.ParseIntDefault(strings.TrimPrefix(data, "prodskip:"), -1)
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateProductCreate || state.Step != step {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}
	questions := productQuestions(state.Data["product_type"])
	if step < 0 || step >= len(questions) || !questions[step].optional {
		return c.Respond(&tb.CallbackResponse{Text: "This step is required.", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{Text: "Skipped"}); err != nil {
		return err
	}
	return h.advanceProductCreate(c, ctx, userID, state, step)
}

func (h *AdminHandler) handleProductTypeCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	parts := strings.Split(strings.TrimPrefix(data, "ptype:"), ":")
	productType := strings.ToLower(parts[0])

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}

	switch state.State {
	case fsm.StateProductCreate:
		if state.Step != 0 {
			return c.Respond(&tb.CallbackResponse{Text: "The product type is already set.", ShowAlert: true})
		}
		if productWizardType(productType) == "" {
			return c.Respond(&tb.CallbackResponse{Text: "Choose Medicine or Equipment.", ShowAlert: true})
		}
		state.Data["product_type"] = productType
		if err := c.Respond(&tb.CallbackResponse{Text: services.ProductTypeLabel(productType)}); err != nil {
			return err
		}
		return h.advanceProductCreate(c, ctx, userID, state, 0)

	case fsm.StateProductEditField:
		if !services.ValidProductType(productType) {
			return c.Respond(&tb.CallbackResponse{Text: "Unknown product type", ShowAlert: true})
		}
		if state.Data["field"] != "product_type" {
			return c.Respond(&tb.CallbackResponse{Text: "That field is not open.", ShowAlert: true})
		}
		if err := h.applyProductEdit(ctx, userID, state, "product_type", productType); err != nil {
			return c.Respond(&tb.CallbackResponse{Text: "❌ " + err.Error()})
		}
		if err := c.Respond(&tb.CallbackResponse{Text: "Type updated"}); err != nil {
			return err
		}
		product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
		if err != nil {
			return c.Send("✅ Type updated.")
		}
		return h.showProductEditMenu(c, product)
	}

	return c.Respond(&tb.CallbackResponse{Text: "Nothing to update", ShowAlert: true})
}
