package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

func TestProductQuestionsByType(t *testing.T) {
	medicine := productQuestions(services.ProductTypeMedicine)
	if len(medicine) != 6 {
		t.Fatalf("medicine questions = %d, want 6", len(medicine))
	}
	if medicine[0].key != "type" || medicine[0].optional {
		t.Error("type must be the first required question")
	}
	if medicine[1].key != "identity" || medicine[1].optional {
		t.Error("identity must be required")
	}
	if got := strings.Join(medicine[1].fields, ","); got != "name,brand,generic_name,strength,dosage_form" {
		t.Errorf("medicine identity fields = %q", got)
	}
	for _, step := range []int{2, 3, 4} {
		if !medicine[step].optional {
			t.Errorf("step %d should be skippable", step)
		}
	}
	if medicine[5].key != "review" {
		t.Errorf("last step = %q, want review", medicine[5].key)
	}

	equipment := productQuestions(services.ProductTypeEquipment)
	if got := strings.Join(equipment[1].fields, ","); got != "name,brand,equipment_info" {
		t.Errorf("equipment identity fields = %q", got)
	}
	if strings.Join(equipment[4].fields, ",") != "manufacturer,origin_country,notes" {
		t.Errorf("equipment details = %q", strings.Join(equipment[4].fields, ","))
	}
}

func TestProductWizardTypeRequiresMedicineOrEquipment(t *testing.T) {
	if got := productWizardType("Medicine"); got != services.ProductTypeMedicine {
		t.Errorf("medicine = %q", got)
	}
	if got := productWizardType("equipment"); got != services.ProductTypeEquipment {
		t.Errorf("equipment = %q", got)
	}
	for _, value := range []string{"", "general", "skip", "bogus"} {
		if got := productWizardType(value); got != "" {
			t.Errorf("productWizardType(%q) = %q, want empty", value, got)
		}
	}
}

func TestProductQuestionKeyboardOffersOnlyWizardTypes(t *testing.T) {
	state := &services.FSMState{
		State: fsm.StateProductCreate,
		Data:  map[string]string{"org_short": "abc123def456"},
		Step:  0,
	}
	markup := productQuestionKeyboard(state)
	buttons := map[string]bool{}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			buttons[button.Data] = true
		}
	}
	if !buttons["ptype:medicine:0"] || !buttons["ptype:equipment:0"] {
		t.Fatalf("type keyboard buttons = %v", buttons)
	}
	if buttons["ptype:general:0"] {
		t.Error("general must not be offered by the wizard")
	}
	if buttons["prodskip:0"] {
		t.Error("type must not be skippable")
	}
	if !buttons["prodcancel:abc123def456"] {
		t.Error("type keyboard must keep the cancel button")
	}
}

func TestProductQuestionKeyboardSkipsOnlyOptionalGroups(t *testing.T) {
	identity := &services.FSMState{
		State: fsm.StateProductCreate,
		Data:  map[string]string{"product_type": services.ProductTypeMedicine, "org_short": "abc"},
		Step:  1,
	}
	for _, row := range productQuestionKeyboard(identity).InlineKeyboard {
		for _, button := range row {
			if strings.HasPrefix(button.Data, "prodskip:") {
				t.Fatal("identity must not offer skip")
			}
		}
	}

	commercial := &services.FSMState{
		State: fsm.StateProductCreate,
		Data:  map[string]string{"product_type": services.ProductTypeMedicine, "org_short": "abc"},
		Step:  2,
	}
	found := false
	for _, row := range productQuestionKeyboard(commercial).InlineKeyboard {
		for _, button := range row {
			if button.Data == "prodskip:2" {
				found = true
			}
		}
	}
	if !found {
		t.Error("commercial group must offer skip")
	}
}

func TestParseProductGroupAnswerLabelsAnyOrder(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	updates, err := parseProductGroupAnswer(strings.Join([]string{
		"Form: Tablet",
		"Name: Panadol 500mg",
		"Generic: Paracetamol",
		"Brand: Panadol",
		"Strength: 500mg",
	}, "\n"), q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["name"] != "Panadol 500mg" || updates["brand"] != "Panadol" ||
		updates["generic_name"] != "Paracetamol" || updates["strength"] != "500mg" {
		t.Errorf("updates = %#v", updates)
	}
	if updates["dosage_form"] != "tablet" {
		t.Errorf("dosage form = %q, want tablet", updates["dosage_form"])
	}
}

func TestParseProductGroupAnswerPipeOrder(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	updates, err := parseProductGroupAnswer("Panadol|Panadol|Paracetamol|500mg|tablet", q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["name"] != "Panadol" || updates["generic_name"] != "Paracetamol" {
		t.Errorf("updates = %#v", updates)
	}
}

func TestParseProductGroupAnswerLabeledPipe(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	updates, err := parseProductGroupAnswer(
		"Name: Panadol | Brand: Panadol | Generic: Paracetamol | Strength: 500mg | Form: tablet", q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["name"] != "Panadol" || updates["dosage_form"] != "tablet" {
		t.Errorf("updates = %#v", updates)
	}
}

func TestParseProductGroupAnswerPipeValueWithColon(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 4)
	updates, err := parseProductGroupAnswer("06/2027|GSK|India|Take 2: daily", q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["notes"] != "Take 2: daily" {
		t.Errorf("notes = %q, want colon preserved", updates["notes"])
	}
}

func TestParseProductGroupAnswerLabeledPipeRequiresEverySegment(t *testing.T) {
	q := productQuestionAt(services.ProductTypeEquipment, 1)
	_, err := parseProductGroupAnswer("Name: Scanner || Brand: Acme", q)
	if err == nil {
		t.Fatal("empty labeled segment must be rejected")
	}
	if !strings.Contains(err.Error(), "Label: value") {
		t.Errorf("error = %q, want label guidance", err)
	}
}

func TestParseProductGroupAnswerStripsCopiedBullets(t *testing.T) {
	q := productQuestionAt(services.ProductTypeEquipment, 1)
	updates, err := parseProductGroupAnswer("• *Name*: Scanner\n- Brand: Acme", q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["name"] != "Scanner" || updates["brand"] != "Acme" {
		t.Errorf("updates = %#v", updates)
	}
}

func TestProductIdentityNoticeByType(t *testing.T) {
	if got := productIdentityNotice(services.ProductTypeEquipment); !strings.Contains(got, "Name or Brand") {
		t.Errorf("equipment notice = %q", got)
	}
	if got := productIdentityNotice(services.ProductTypeMedicine); !strings.Contains(got, "Name, Generic, or Brand") {
		t.Errorf("medicine notice = %q", got)
	}
}

func TestProductDisplayNameFallsBackToLegacyEquipmentName(t *testing.T) {
	d := map[string]string{
		"product_type":   services.ProductTypeMedicine,
		"equipment_name": "Legacy Device",
	}
	if got := productDisplayName(d); got != "Legacy Device" {
		t.Errorf("display name = %q", got)
	}
}

func TestParseProductGroupAnswerSingleValueUsesFirstField(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	updates, err := parseProductGroupAnswer("Panadol", q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["name"] != "Panadol" {
		t.Errorf("name = %q", updates["name"])
	}
}

func TestParseProductGroupAnswerRejectsUnknownField(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	_, err := parseProductGroupAnswer("Colour: red", q)
	if err == nil {
		t.Fatal("unknown field must be rejected")
	}
	if !strings.Contains(err.Error(), "Name") {
		t.Errorf("error should list accepted fields, got %q", err)
	}
}

func TestParseProductGroupAnswerClearsField(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	updates, err := parseProductGroupAnswer("Name: -", q)
	if err != nil {
		t.Fatal(err)
	}
	if updates["name"] != "" {
		t.Errorf("name = %q, want cleared", updates["name"])
	}
}

func TestParseProductGroupAnswerValidatesValues(t *testing.T) {
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	if _, err := parseProductGroupAnswer("Form: pill", q); err == nil {
		t.Error("invalid dosage form must be rejected")
	}
	commercial := productQuestionAt(services.ProductTypeMedicine, 2)
	if _, err := parseProductGroupAnswer("Stock: lots", commercial); err == nil {
		t.Error("invalid stock must be rejected")
	}
	details := productQuestionAt(services.ProductTypeMedicine, 4)
	updates, err := parseProductGroupAnswer("Expiry: 06/2027", details)
	if err != nil {
		t.Fatal(err)
	}
	if updates["expiry"] != "2027-06-30" {
		t.Errorf("expiry = %q, want end of month", updates["expiry"])
	}
}

func TestProductHasIdentity(t *testing.T) {
	for _, key := range []string{"name", "generic_name", "brand"} {
		if !productHasIdentity(map[string]string{key: "x"}) {
			t.Errorf("%s should count as identity", key)
		}
	}
	if productHasIdentity(map[string]string{"equipment_info": "infrared"}) {
		t.Error("equipment info alone is not a name")
	}
}

func TestProductDisplayName(t *testing.T) {
	if got := productDisplayName(map[string]string{
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol 500mg",
		"generic_name": "Paracetamol",
	}); got != "Panadol 500mg" {
		t.Errorf("direct name = %q", got)
	}
	if got := productDisplayName(map[string]string{
		"product_type": services.ProductTypeMedicine,
		"generic_name": "Paracetamol",
		"strength":     "500mg",
	}); got != "Paracetamol 500mg" {
		t.Errorf("composed medicine = %q", got)
	}
	if got := productDisplayName(map[string]string{
		"product_type": services.ProductTypeEquipment,
		"name":         "Digital thermometer",
	}); got != "Digital thermometer" {
		t.Errorf("equipment = %q", got)
	}
	if got := productDisplayName(map[string]string{
		"product_type": services.ProductTypeMedicine,
		"brand":        "Panadol",
	}); got != "Panadol" {
		t.Errorf("brand-only = %q", got)
	}
}

func TestProductReviewTextShowsGroupedFields(t *testing.T) {
	text := productReviewText(map[string]string{
		"product_type":     services.ProductTypeMedicine,
		"name":             "Panadol 500mg",
		"brand":            "Panadol",
		"generic_name":     "Paracetamol",
		"strength":         "500mg",
		"dosage_form":      "tablet",
		"price":            "12.5",
		"stock":            "300",
		"units_per_box":    "20",
		"boxes_per_carton": "10",
		"pack_size":        "10 x 20",
		"expiry":           "2027-06-30",
		"manufacturer":     "GSK",
		"origin_country":   "India",
		"notes":            "Store below 25C",
	})
	for _, want := range []string{
		"Review product", "Type: *Medicine*", "Name: *Panadol 500mg*",
		"Brand: Panadol", "Generic: Paracetamol", "Strength: 500mg", "Form: tablet",
		"Price: 12.50 ETB", "Stock: 300", "Units per box: 20", "Boxes per carton: 10",
		"Pack size: 10 x 20", "Expiry: 2027-06-30", "Manufacturer: GSK",
		"Origin: India", "Notes: Store below 25C",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("review missing %q:\n%s", want, text)
		}
	}
}

func TestProductReviewTextEquipmentOmitsMedicineFields(t *testing.T) {
	text := productReviewText(map[string]string{
		"product_type":   services.ProductTypeEquipment,
		"name":           "Digital thermometer",
		"brand":          "Omron",
		"equipment_info": "Non-contact infrared",
	})
	for _, want := range []string{"Type: *Equipment*", "Name: *Digital thermometer*", "Brand: Omron", "Model/Spec: Non-contact infrared"} {
		if !strings.Contains(text, want) {
			t.Errorf("review missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"Generic:", "Strength:", "Form:", "Expiry:"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("equipment review should not show %q:\n%s", unwanted, text)
		}
	}
}

func TestProductReviewMarkupHasSaveEditAndCancel(t *testing.T) {
	markup := productReviewMarkup()
	buttons := map[string]bool{}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			buttons[button.Data] = true
		}
	}
	for _, want := range []string{
		"prodreview:save", "prodreview:cancel", "prodreview:edit:identity",
		"prodreview:edit:commercial", "prodreview:edit:packaging", "prodreview:edit:details",
	} {
		if !buttons[want] {
			t.Errorf("review keyboard missing %q", want)
		}
	}
}

func TestNormalizeReviewGroup(t *testing.T) {
	cases := map[string]string{
		"price":       "commercial",
		"price/stock": "commercial",
		"pack":        "packaging",
		"detail":      "details",
		"name":        "identity",
		"identity":    "identity",
	}
	for input, want := range cases {
		if got := normalizeReviewGroup(input); got != want {
			t.Errorf("normalizeReviewGroup(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestParseStrictNumberCurrencyForms(t *testing.T) {
	for _, input := range []string{"12.50", "ETB 12.50", "12.50 ETB", "12.50 Birr", "Br 12.50", "1,250.50"} {
		if _, ok := parseStrictNumber(input); !ok {
			t.Errorf("parseStrictNumber(%q) failed", input)
		}
	}
}

func TestValidateProductFieldValueNameLimit(t *testing.T) {
	if _, err := validateProductFieldValue("name", strings.Repeat("a", 200)); err != nil {
		t.Fatalf("200-character name should be accepted: %v", err)
	}
	if _, err := validateProductFieldValue("name", strings.Repeat("a", 201)); err == nil {
		t.Fatal("201-character name must be rejected")
	}
	if _, err := validateProductFieldValue("name", strings.Repeat("ሰ", 200)); err != nil {
		t.Fatalf("200 multi-byte characters should be accepted: %v", err)
	}
	if _, err := validateProductFieldValue("name", strings.Repeat("ሰ", 201)); err == nil {
		t.Fatal("201 multi-byte characters must be rejected")
	}
}

func TestValidateProductFieldValueRejectsNegativePrice(t *testing.T) {
	if _, err := validateProductFieldValue("price", "-1"); err == nil {
		t.Fatal("negative price must be rejected")
	}
}

func TestProductReviewTextShowsNotSet(t *testing.T) {
	text := productReviewText(map[string]string{
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	})
	for _, want := range []string{"Brand: not set", "Price: not set", "Stock: not set", "Notes: not set"} {
		if !strings.Contains(text, want) {
			t.Errorf("review missing %q:\n%s", want, text)
		}
	}
}

func TestProductQuestionIndexFindsReviewGroups(t *testing.T) {
	for _, tc := range []struct {
		productType string
		group       string
		want        int
	}{
		{services.ProductTypeMedicine, "identity", 1},
		{services.ProductTypeMedicine, "commercial", 2},
		{services.ProductTypeMedicine, "packaging", 3},
		{services.ProductTypeMedicine, "details", 4},
		{services.ProductTypeEquipment, "identity", 1},
		{services.ProductTypeEquipment, "details", 4},
	} {
		if got := productQuestionIndex(tc.productType, tc.group); got != tc.want {
			t.Errorf("productQuestionIndex(%q, %q) = %d, want %d",
				tc.productType, tc.group, got, tc.want)
		}
	}
}

func TestApplyProductGroupAnswerPreservesValidFieldsOnError(t *testing.T) {
	data := map[string]string{"name": "Panadol"}
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	if err := applyProductGroupAnswer(data, q, "Form: pill"); err == nil {
		t.Fatal("invalid form must be rejected")
	}
	if data["name"] != "Panadol" {
		t.Errorf("valid field was lost: %#v", data)
	}
	if _, ok := data["dosage_form"]; ok {
		t.Errorf("invalid field was stored: %#v", data)
	}
}

func TestApplyProductGroupAnswerRequiresIdentity(t *testing.T) {
	data := map[string]string{}
	q := productQuestionAt(services.ProductTypeMedicine, 1)
	if err := applyProductGroupAnswer(data, q, "Strength: 500mg"); err == nil {
		t.Fatal("identity group without a name source must be rejected")
	}
	if len(data) != 0 {
		t.Errorf("rejected group changed data: %#v", data)
	}
	if err := applyProductGroupAnswer(data, q, "Generic: Paracetamol"); err != nil {
		t.Fatal(err)
	}
	if data["generic_name"] != "Paracetamol" {
		t.Errorf("data = %#v", data)
	}
}

func TestParseStrictNumberRejectsNonFinite(t *testing.T) {
	for _, input := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		if _, ok := parseStrictNumber(input); ok {
			t.Errorf("parseStrictNumber(%q) accepted a non-finite value", input)
		}
	}
}

func TestProductDisplayNameUsesLegacyEquipmentName(t *testing.T) {
	if got := productDisplayName(map[string]string{
		"product_type":   services.ProductTypeEquipment,
		"equipment_name": "Digital thermometer",
	}); got != "Digital thermometer" {
		t.Errorf("legacy equipment name = %q", got)
	}
}

type wizardTestContext struct {
	tb.Context
	text      string
	sent      []string
	responded []string
}

func (c *wizardTestContext) Sender() *tb.User { return &tb.User{ID: 1} }
func (c *wizardTestContext) Text() string     { return c.text }
func (c *wizardTestContext) Send(what interface{}, opts ...interface{}) error {
	if text, ok := what.(string); ok {
		c.sent = append(c.sent, text)
	}
	return nil
}
func (c *wizardTestContext) Respond(resp ...*tb.CallbackResponse) error {
	for _, r := range resp {
		c.responded = append(c.responded, r.Text)
	}
	return nil
}

func newWizardTestHandler(t *testing.T, state string, data map[string]string, step int) (*AdminHandler, *fsm.Manager) {
	t.Helper()
	manager := fsm.NewManager(fsm.NewMemoryStore())
	if err := manager.SetState(context.Background(), 1, state, data, step); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	return &AdminHandler{fsm: manager}, manager
}

func lastSent(c *wizardTestContext) string {
	if len(c.sent) == 0 {
		return ""
	}
	return c.sent[len(c.sent)-1]
}

func TestHandleProductCreateStepRejectsInvalidGroupAndKeepsAnswers(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 1)
	c := &wizardTestContext{}
	if err := h.handleProductCreateStep(c, "Form: pill"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "not a valid dosage form") {
		t.Errorf("expected dosage-form error, got %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 1 || state.Data["name"] != "Panadol" {
		t.Errorf("state changed after error: %+v", state)
	}
	if _, ok := state.Data["dosage_form"]; ok {
		t.Errorf("invalid dosage form was stored: %+v", state.Data)
	}
}

func TestHandleProductCreateStepRequiresIdentity(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 1)
	c := &wizardTestContext{}
	if err := h.handleProductCreateStep(c, "Strength: 500mg"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "at least one of Name, Generic, or Brand") {
		t.Errorf("expected identity error, got %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 1 {
		t.Errorf("step = %d, want 1", state.Step)
	}
	if _, ok := state.Data["strength"]; ok {
		t.Errorf("rejected group was stored: %+v", state.Data)
	}
}

func TestHandleProductSkipOptionalGroup(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 2)
	c := &wizardTestContext{}
	if err := h.handleProductSkipCallback(c, "prodskip:2"); err != nil {
		t.Fatal(err)
	}
	if len(c.responded) == 0 || c.responded[0] != "Skipped" {
		t.Errorf("responded = %v", c.responded)
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 3 {
		t.Errorf("step = %d, want 3", state.Step)
	}
	if !strings.Contains(lastSent(c), "Step 4 of 6 — Packaging") {
		t.Errorf("prompt = %q", lastSent(c))
	}
}

func TestHandleProductSkipRejectsRequiredGroup(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 1)
	c := &wizardTestContext{}
	if err := h.handleProductSkipCallback(c, "prodskip:1"); err != nil {
		t.Fatal(err)
	}
	if len(c.responded) == 0 || !strings.Contains(c.responded[0], "required") {
		t.Errorf("responded = %v", c.responded)
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 1 {
		t.Errorf("step = %d, want 1", state.Step)
	}
}

func TestHandleProductCreateStepDoneMovesToReview(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 2)
	c := &wizardTestContext{}
	if err := h.handleProductCreateStep(c, "done"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "Review product") {
		t.Errorf("prompt = %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.State != fsm.StateProductReview || state.Step != productReviewStep {
		t.Errorf("state = %+v", state)
	}
}

func TestHandleProductTypeCallbackMovesToIdentity(t *testing.T) {
	data := map[string]string{
		"company_id": "company",
		"org_short":  "org",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 0)
	c := &wizardTestContext{}
	if err := h.handleProductTypeCallback(c, "ptype:equipment:0"); err != nil {
		t.Fatal(err)
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 1 || state.Data["product_type"] != services.ProductTypeEquipment {
		t.Errorf("state = %+v", state)
	}
	if !strings.Contains(lastSent(c), "Model/Spec") || strings.Contains(lastSent(c), "Generic") {
		t.Errorf("equipment identity prompt = %q", lastSent(c))
	}
}

func TestHandleProductReviewCallbackEditReturnsToGroup(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductReview, data, productReviewStep)
	c := &wizardTestContext{}
	if err := h.handleProductReviewCallback(c, "prodreview:edit:commercial"); err != nil {
		t.Fatal(err)
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.State != fsm.StateProductCreate || state.Step != 2 {
		t.Errorf("state = %+v", state)
	}
	if !strings.Contains(lastSent(c), "Step 3 of 6 — Price and stock") {
		t.Errorf("prompt = %q", lastSent(c))
	}
}

func TestResumeOnboardingGroupedQuestion(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, _ := newWizardTestHandler(t, fsm.StateProductCreate, data, 3)
	c := &wizardTestContext{}
	if err := h.resumeOnboarding(c, context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "Step 4 of 6 — Packaging") {
		t.Errorf("prompt = %q", lastSent(c))
	}
}

func TestResumeOnboardingReview(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, _ := newWizardTestHandler(t, fsm.StateProductReview, data, productReviewStep)
	c := &wizardTestContext{}
	if err := h.resumeOnboarding(c, context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "Review product") {
		t.Errorf("prompt = %q", lastSent(c))
	}
}

func TestHandleProductCreateStepRejectsInvalidPrice(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 2)
	c := &wizardTestContext{}
	if err := h.handleProductCreateStep(c, "Price: free"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "not a number") {
		t.Errorf("expected price error, got %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 2 {
		t.Errorf("step = %d, want 2", state.Step)
	}
	if _, ok := state.Data["price"]; ok {
		t.Errorf("invalid price was stored: %+v", state.Data)
	}
}

func TestHandleProductCreateStepCancel(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 1)
	c := &wizardTestContext{}
	if err := h.handleProductCreateStep(c, "cancel"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "Cancelled") {
		t.Errorf("prompt = %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state != nil {
		t.Errorf("state was not cleared: %+v", state)
	}
}

func TestHandleProductReviewCallbackCancel(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductReview, data, productReviewStep)
	c := &wizardTestContext{}
	if err := h.handleProductReviewCallback(c, "prodreview:cancel"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "Cancelled") {
		t.Errorf("prompt = %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state != nil {
		t.Errorf("state was not cleared: %+v", state)
	}
}

func TestHandleProductCreateStepRejectsInvalidStock(t *testing.T) {
	data := map[string]string{
		"company_id":   "company",
		"org_short":    "org",
		"product_type": services.ProductTypeMedicine,
		"name":         "Panadol",
	}
	h, manager := newWizardTestHandler(t, fsm.StateProductCreate, data, 2)
	c := &wizardTestContext{}
	if err := h.handleProductCreateStep(c, "Stock: lots"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastSent(c), "whole number") {
		t.Errorf("expected stock error, got %q", lastSent(c))
	}
	state, _ := manager.GetState(context.Background(), 1)
	if state.Step != 2 {
		t.Errorf("step = %d, want 2", state.Step)
	}
	if _, ok := state.Data["stock"]; ok {
		t.Errorf("invalid stock was stored: %+v", state.Data)
	}
}
