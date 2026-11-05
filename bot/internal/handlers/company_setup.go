package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// A company is created from /org new with a name, but the schema carries a full
// profile: contact details and the licence document that decides whether the
// organisation can legally trade at all. None of it could be entered, because
// the only writer was a command taking free-form arguments that an operator has
// to remember rather than be prompted for.
//
// This is the guided replacement. Each answer is written as it is given, so an
// interrupted session loses nothing, and every question can be skipped and
// revisited later.

type setupField struct {
	key     string
	label   string
	example string
	// required blocks the "finish early" shortcut, so a wizard cannot be
	// completed with the one field that makes the organisation addressable.
	required bool
	// choice restricts the answer to a fixed set, offered as inline buttons.
	choice []string
}

// The wizard asks only what the organisation card and the approval review
// actually use. Name and kind identify it, address and phone reach it, TIN
// appears on the permit, and the licence document is attached at the end rather
// than typed as a number.
var companySetupFields = []setupField{
	{key: "name", label: "Organisation name", example: "Acme Pharmaceuticals PLC", required: true},
	{key: "org_type", label: "Organisation type", example: "wholesale or import", required: true,
		choice: services.OrgTypeOptions()},
	{key: "address", label: "Full address", example: "Bole Sub City, Addis Ababa"},
	{key: "phone", label: "Phone", example: "+251911234567"},
	{key: "tin_number", label: "TIN number", example: "1234567890"},
	{key: "license_media", label: "Licence document", example: "attach a PDF, JPG or PNG"},
}

// setupFieldIndex returns the step number of a field, or -1.
func setupFieldIndex(key string) int {
	for i, f := range companySetupFields {
		if f.key == key {
			return i
		}
	}
	return -1
}

// skipTokens are the answers treated as "leave this blank". A dash is the
// conventional shorthand, but a phone keyboard has a dash key right next to
// space and people type "none" or "N/A" unprompted.
var skipTokens = map[string]bool{
	"-": true, "--": true, "skip": true, "none": true, "n/a": true,
	"na": true, "later": true, "no": true,
}

// handleOrgSetupCommand starts the guided profile entry for one organisation.
func (h *AdminHandler) handleOrgSetupCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/org setup <org>`\n\n" +
			"An org is a short id, a full id, an invite code, or a name prefix.\n" +
			"Example: `/org setup acme`")
	}

	ctx := context.Background()
	comp, err := h.resolveCompanyForInput(c, ctx, a[0])
	if err != nil {
		return c.Send(fmt.Sprintf("❌ %s", err.Error()))
	}
	return h.startCompanySetup(c, comp.ID)
}

// startNewOrgWizard begins onboarding at step zero with no organisation in play,
// so the first answer creates it. This is the button path from the dashboard,
// and the one an operator actually uses.
//
// It reuses StateCompanySetup rather than adding a second state: the questions
// after the name are identical, and two states over one question list is how
// the two paths start disagreeing.
func (h *AdminHandler) startNewOrgWizard(c tb.Context) error {
	ctx := context.Background()

	// Abandoning a half-finished organisation to start another would leave the
	// first one pending forever with no way back, so it is refused explicitly
	// rather than silently replaced.
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}
	if h.inOnboarding(c) || h.hasIncompleteProfile(ctx, ws) {
		return c.Send("⏳ You already have an unfinished setup.\n\n"+
			"Press *Continue setup* on the dashboard to carry on.",
			tb.ModeMarkdown)
	}

	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateCompanySetup, map[string]string{}, 0); err != nil {
		return c.Send("❌ Could not start: " + err.Error())
	}
	return c.Send(nextSetupQuestion(0), setupQuestionKeyboard(0), tb.ModeMarkdown)
}

// setupQuestionKeyboard offers the allowed values as buttons when a question
// has a fixed answer set. Free-text is still accepted, so an operator who
// types "wholesale" is not told to use the buttons they had not noticed.
func setupQuestionKeyboard(step int) *tb.ReplyMarkup {
	if step >= 0 && step < len(companySetupFields) {
		if choices := companySetupFields[step].choice; len(choices) > 0 {
			markup := &tb.ReplyMarkup{}
			buttons := make([]tb.Btn, 0, len(choices))
			for _, choice := range choices {
				buttons = append(buttons, tb.Btn{
					Text: services.OrgTypeLabel(choice),
					Data: "orgt:" + choice,
				})
			}
			inlineRow(markup, buttons...)
			return markup
		}
		if companySetupFields[step].required {
			return adminPromptKeyboard("")
		}
	}
	return adminPromptKeyboard(fmt.Sprintf("orgskip:%d", step))
}

// resumeOnboarding re-enters whatever wizard the sender left open, telling them
// which question they are on rather than restarting.
func (h *AdminHandler) resumeOnboarding(c tb.Context, ctx context.Context) error {
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return h.resumeIncompleteProfile(c, ctx)
	}

	switch state.State {
	case fsm.StateCompanySetup:
		if state.Step >= len(companySetupFields) {
			return h.finishCompanySetup(c, ctx, userID, state.Data["company_id"], state.Data["org_short"], "")
		}
		return c.Send("⏯ Continuing organisation setup.\n\n"+nextSetupQuestion(state.Step),
			setupQuestionKeyboard(state.Step), tb.ModeMarkdown)

	case fsm.StateProductCreate:
		if productWizardType(state.Data["product_type"]) == "" || state.Step <= 0 {
			return h.showProductQuestion(c, ctx, userID, state, 0)
		}
		if state.Step >= productReviewStep {
			return h.showProductReview(c, ctx, userID, state)
		}
		return c.Send("⏯ Continuing the product builder.\n\n"+
			productQuestionPrompt(state.Data["product_type"], state.Step),
			productQuestionKeyboard(state), tb.ModeMarkdown)

	case fsm.StateProductReview:
		return h.showProductReview(c, ctx, userID, state)

	case fsm.StateProductPaste:
		short := state.Data["org_short"]
		return c.Send("⏯ The paste session is still open. Send the product blocks again.\n\n"+
			"Nothing was saved from the previous message.",
			productCancelMarkup(short), tb.ModeMarkdown)

	case fsm.StateProductRawEdit:
		product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), state.Data["product_short"])
		if err != nil {
			return h.resumeIncompleteProfile(c, ctx)
		}
		raw := state.Data["raw_new_text"]
		if raw == "" {
			raw = state.Data["raw_original"]
		}
		return h.sendRawEditorPrompt(c, product, raw, state.Data["raw_mode"])

	case fsm.StateProductImage:
		return h.promptProductImage(c, state.Data["product_name"])

	case fsm.StateOrgLicenceUpload:
		comp, err := h.supabase.GetCompanyByID(ctx, h.workspaceID(c), state.Data["company_id"])
		if err != nil {
			return h.resumeIncompleteProfile(c, ctx)
		}
		return h.sendOrgLicence(c, comp)

	case fsm.StateOrgEditField:
		return h.promptOrgEditField(c, ctx, userID, state)

	case fsm.StateProductEditField:
		return h.promptProductEditField(c, ctx, userID, state)

	case fsm.StateContacts:
		return h.continueContacts(c, ctx, userID, state)
	}
	return c.Send("There is nothing to continue.")
}

// resumeIncompleteProfile recovers a setup that survived a Redis restart.
// The question answers are already in Postgres; only the cursor was lost.
func (h *AdminHandler) resumeIncompleteProfile(c tb.Context, ctx context.Context) error {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID:       h.workspaceID(c),
		ProfileIncomplete: true,
		IncludeSuspended:  true,
		Limit:             20,
	})
	if err != nil {
		return c.Send("❌ Could not look up unfinished setups.")
	}
	if page.Empty() {
		return c.Send("There is nothing to continue. Start from *New organisation* on the dashboard.")
	}
	if len(page.Items) == 1 {
		return h.startCompanySetup(c, page.Items[0].ID)
	}

	markup := &tb.ReplyMarkup{}
	for _, org := range page.Items {
		inlineRow(markup, tb.Btn{
			Text: truncateLabel(org.Name),
			Data: "org:" + services.ShortID(org.ID) + ":setup",
		})
	}
	inlineRow(markup, homeButton())
	return c.Send("⏯ *Choose the setup to continue*", markup, tb.ModeMarkdown)
}

// handleOrgSetupCommandWithID starts the wizard from an inline button, where the
// organisation has already been resolved to a full id.
func (h *AdminHandler) handleOrgSetupCommandWithID(c tb.Context, companyID string) error {
	return h.startCompanySetup(c, companyID)
}

// startCompanySetup is the single entry point for the wizard, shared by the
// typed command and the inline button so the two cannot drift apart.
func (h *AdminHandler) startCompanySetup(c tb.Context, companyID string) error {
	ctx := context.Background()

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), companyID)
	if err != nil {
		return c.Send("❌ Could not load the organisation: " + err.Error())
	}

	step := firstMissingSetupStep(profile)
	markup := &tb.ReplyMarkup{}
	data := map[string]string{
		"company_id": companyID,
		"org_short":  services.ShortID(companyID),
		"name":       profile.Name,
		"org_type":   profile.OrgType,
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateCompanySetup, data, step); err != nil {
		return c.Send("❌ Could not start the setup: " + err.Error())
	}
	if step < 0 {
		h.fsm.ClearState(ctx, c.Sender().ID)
		_ = h.supabase.MarkCompanyProfileComplete(ctx, h.workspaceID(c), companyID, c.Sender().ID)
		inlineRow(markup,
			tb.Btn{Text: "✏️ Edit details", Data: "orge:" + services.ShortID(companyID) + ":menu"},
			tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
		)
		return c.Send(companySetupIntro(profile)+"\n\nEverything is already recorded.",
			markup, tb.ModeMarkdown)
	}
	return c.Send(companySetupIntro(profile)+"\n\n"+nextSetupQuestion(step),
		setupQuestionKeyboard(step), tb.ModeMarkdown)
}

// firstMissingSetupStep is where a resumed wizard should start: the first
// question without an answer. Returning -1 means the profile is complete.
func firstMissingSetupStep(p *services.CompanyProfile) int {
	for i, f := range companySetupFields {
		value := ""
		switch f.key {
		case "name":
			value = p.Name
		case "org_type":
			value = p.OrgType
		case "address":
			value = p.Address
		case "phone":
			value = p.Phone
		case "tin_number":
			value = p.TINNumber
		case "license_media":
			if p.LicenseMediaID != nil {
				value = *p.LicenseMediaID
			}
		}
		if strings.TrimSpace(value) == "" {
			return i
		}
	}
	return -1
}

// handleOrgSetupStep consumes one answer and asks the next question.
//
// The write happens before the next prompt rather than at the end, so a dropped
// connection or a restart halfway through leaves a partial profile instead of
// nothing at all.
func (h *AdminHandler) handleOrgSetupStep(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	ws, ok := h.requireWorkspace(c)
	if !ok {
		return nil
	}

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("The setup session expired. Send `/org setup <org>` to start again.")
	}

	companyID := state.Data["company_id"]
	step := state.Step
	if step < 0 || step >= len(companySetupFields) {
		return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "Setup finished.")
	}
	field := companySetupFields[step]

	// The create path has no organisation yet, so the first answer becomes the
	// name and creates it. Everything after that is the ordinary profile write.
	// Two entry points, one state, one code path from step 1 onwards.
	if companyID == "" {
		if strings.EqualFold(strings.TrimSpace(text), "cancel") {
			h.fsm.ClearState(ctx, userID)
			return c.Send("Cancelled. No organisation was created.")
		}
		if !field.required {
			return c.Send("❌ " + field.label + " is required to create an organisation.")
		}
		name := strings.TrimSpace(text)
		if err := validateSetupField(field, name); err != nil {
			return c.Send("❌ " + err.Error())
		}

		comp, err := h.supabase.CreateCompanyForAdmin(ctx, ws, name, userID)
		if err != nil {
			return c.Send("❌ " + err.Error())
		}
		companyID = comp.ID
		state.Data["company_id"] = companyID
		state.Data["org_short"] = services.ShortID(companyID)
		state.Data["name"] = name
		// Make the new organisation active, so the licence attachment and the
		// product builder that follow know which organisation they belong to
		// without asking for it again.
		_ = h.fsm.SetActiveOrg(ctx, userID, services.ShortID(companyID))

		if err := h.fsm.SetState(ctx, userID, fsm.StateCompanySetup, state.Data, step+1); err != nil {
			return c.Send("✅ Created *" + escapeMD(name) + "*\n\n❌ But progress could not be saved: " + err.Error())
		}
		return c.Send(fmt.Sprintf("✅ Created *%s*\nID: `%s`\n\n%s",
			escapeMD(name), services.ShortID(companyID), nextSetupQuestion(step+1)),
			setupQuestionKeyboard(step+1), tb.ModeMarkdown)
	}

	trimmed := strings.TrimSpace(text)
	if strings.EqualFold(trimmed, "cancel") {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled. Nothing was changed since your last answer.")
	}

	// "done" stops early, but only once the two fields that make the
	// organisation identifiable exist. Accepting it at the first question
	// produced an organisation with no name to show on any screen.
	if strings.EqualFold(trimmed, "done") {
		if !hasRequiredFields(state.Data) {
			return c.Send("❌ Name and organisation type are required before finishing.\n\n"+
				nextSetupQuestion(step), setupQuestionKeyboard(step), tb.ModeMarkdown)
		}
		return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "Setup finished early.")
	}

	// The licence is a file, not a text column. A typed answer here cannot be
	// stored, so the question explains the upload instead of pretending to
	// accept one.
	if field.key == "license_media" {
		if isSkipToken(trimmed) {
			return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "Licence will be missing from the profile.")
		}
		return c.Send("📎 Attach the licence as a PDF, JPG or PNG using the attachment button.\n\n"+
			"Send `-` to finish without it; you can upload it later from the organisation card.", tb.ModeMarkdown)
	}

	if isSkipToken(trimmed) {
		if field.required {
			return c.Send("❌ "+field.label+" is required.\n\n"+nextSetupQuestion(step),
				setupQuestionKeyboard(step), tb.ModeMarkdown)
		}
		// Leaving an answer blank keeps whatever was recorded before; the
		// wizard is a way to fill gaps, not a way to erase a profile by
		// pressing skip.
	} else {
		if err := validateSetupField(field, text); err != nil {
			return c.Send("❌ "+err.Error(), setupQuestionKeyboard(step), tb.ModeMarkdown)
		}
		value := strings.TrimSpace(text)
		if _, err := h.supabase.UpdateCompanyProfile(ctx, ws, companyID, userID, map[string]string{
			field.key: value,
		}); err != nil {
			return c.Send("❌ Could not save " + field.label + ": " + err.Error())
		}
		state.Data[field.key] = value
	}

	if err := h.fsm.SetState(ctx, userID, fsm.StateCompanySetup, state.Data, step+1); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}

	if step+1 >= len(companySetupFields) {
		return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "")
	}
	return c.Send(nextSetupQuestion(step+1), setupQuestionKeyboard(step+1), tb.ModeMarkdown)
}

// handleOrgSetupSkipCallback leaves the current optional answer blank. It
// mirrors the typed "-" path, including finishing when the licence is skipped.
func (h *AdminHandler) handleOrgSetupSkipCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	step := services.ParseIntDefault(strings.TrimPrefix(data, "orgskip:"), -1)

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateCompanySetup || state.Step != step {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}
	if step < 0 || step >= len(companySetupFields) {
		return c.Respond(&tb.CallbackResponse{Text: "That question is no longer active.", ShowAlert: true})
	}
	field := companySetupFields[step]
	if field.required {
		return c.Respond(&tb.CallbackResponse{Text: field.label + " is required.", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{Text: "Skipped"}); err != nil {
		return err
	}

	if field.key == "license_media" {
		return h.finishCompanySetup(c, ctx, userID, state.Data["company_id"], state.Data["org_short"], "Licence will be missing from the profile.")
	}
	if state.Data["company_id"] == "" {
		return c.Send("❌ " + field.label + " is required to create an organisation.")
	}
	if err := h.fsm.SetState(ctx, userID, fsm.StateCompanySetup, state.Data, step+1); err != nil {
		return c.Send("❌ Could not save your progress: " + err.Error())
	}
	if step+1 >= len(companySetupFields) {
		return h.finishCompanySetup(c, ctx, userID, state.Data["company_id"], state.Data["org_short"], "")
	}
	return c.Send(nextSetupQuestion(step+1), setupQuestionKeyboard(step+1), tb.ModeMarkdown)
}

// finishCompanySetup clears the session and shows what was recorded, so a
// mistake is visible immediately instead of being discovered by /licences.
func (h *AdminHandler) finishCompanySetup(c tb.Context, ctx context.Context, userID int64, companyID, orgShort, note string) error {
	h.fsm.ClearState(ctx, userID)

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), companyID)
	if err != nil {
		return c.Send("✅ Setup finished, but the summary could not be loaded: " + err.Error())
	}
	_ = h.supabase.MarkCompanyProfileComplete(ctx, h.workspaceID(c), companyID, userID)

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📦 Products", Data: "orgp:" + orgShort},
		tb.Btn{Text: "📄 Licence", Data: "org:" + orgShort + ":lic"},
	)
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit details", Data: "orge:" + orgShort + ":menu"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)

	header := "✅ *Company setup finished*" + formatNote(note)
	return c.Send(header+"\n\n"+renderCompanyProfileSummary(profile), markup, tb.ModeMarkdown)
}

func companySetupIntro(p *services.CompanyProfile) string {
	filled := countProfileFields(p)
	total := len(companySetupFields)

	return fmt.Sprintf(
		"🏢 *Setting up %s*\nID: `%s`\n\n"+
			"I will ask for %d details, one at a time.\n"+
			"Send `-` to skip an optional question and `done` to stop early once the required ones are in.\n"+
			"Everything is saved as you answer, so nothing is lost if you stop.\n\n"+
			"Already recorded: %d of %d.",
		escapeMD(p.Name), services.ShortID(p.ID), total, filled, total,
	)
}

func nextSetupQuestion(step int) string {
	f := companySetupFields[step]
	if f.key == "license_media" {
		return fmt.Sprintf("*%d/%d* — %s\n\nAttach a PDF, JPG or PNG of the licence.\n\nSend `-` to finish without it.",
			step+1, len(companySetupFields), f.label)
	}
	hint := "Send `-` to skip or `done` to stop."
	if f.required {
		hint = "This answer is required."
	}
	if len(f.choice) > 0 {
		hint = "Tap an option, or type it."
		if !f.required {
			hint += "\n\nSend `-` to skip or `done` to stop."
		}
	}
	return fmt.Sprintf("*%d/%d* — %s\n\nExample: `%s`\n\n%s",
		step+1, len(companySetupFields), f.label, f.example, hint)
}

func formatNote(note string) string {
	if note == "" {
		return ""
	}
	return "\n" + note
}

// validateSetupField rejects input the database would refuse anyway, but with a
// message that names the field. A raw Postgres error here tells the operator
// nothing about which of ten questions they got wrong.
func validateSetupField(f setupField, raw string) error {
	v := strings.TrimSpace(raw)

	switch f.key {
	case "name":
		if v == "" {
			return fmt.Errorf("name cannot be empty")
		}
	case "org_type":
		if !services.ValidOrgType(v) || strings.TrimSpace(v) == "" {
			return fmt.Errorf("choose %s or %s", services.OrgTypeLabel(services.OrgTypeWholesale), services.OrgTypeLabel(services.OrgTypeImport))
		}
	case "tin_number":
		if len(v) > 40 {
			return fmt.Errorf("TIN number is too long (max 40 characters)")
		}
	case "phone":
		if len(v) > 40 {
			return fmt.Errorf("phone is too long (max 40 characters)")
		}
	}

	// Postgres text columns are generous; refuse only what it is not.
	if len(v) > 2000 {
		return fmt.Errorf("%s is too long (max 2000 characters)", f.key)
	}
	return nil
}

// hasRequiredFields reports whether the answers collected so far satisfy the
// mandatory fields, which is what gates the "done" shortcut.
func hasRequiredFields(data map[string]string) bool {
	for _, f := range companySetupFields {
		if f.required && strings.TrimSpace(data[f.key]) == "" {
			return false
		}
	}
	return true
}

func isSkipToken(s string) bool {
	return skipTokens[strings.ToLower(strings.TrimSpace(s))]
}

func countProfileFields(p *services.CompanyProfile) int {
	vals := []string{p.Name, p.OrgType, p.Address, p.Phone, p.TINNumber}
	n := 0
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			n++
		}
	}
	if p.LicenseMediaID != nil {
		n++
	}
	return n
}

// renderCompanyProfileSummary lists only what was actually recorded, so an empty
// row reads as "still missing" rather than as a blank line.
func renderCompanyProfileSummary(p *services.CompanyProfile) string {
	licence := "_missing_"
	if p.LicenseMediaID != nil && strings.TrimSpace(*p.LicenseMediaID) != "" {
		licence = "attached"
	}
	orgType := services.OrgTypeLabel(p.OrgType)
	if orgType == "" {
		orgType = "_missing_"
	}

	rows := []struct{ label, value string }{
		{"Type", orgType},
		{"TIN number", p.TINNumber},
		{"Address", p.Address},
		{"Phone", p.Phone},
		{"Licence", licence},
	}

	var b strings.Builder
	for _, r := range rows {
		v := strings.TrimSpace(r.value)
		if v == "" {
			v = "_missing_"
		} else if v != "_missing_" && v != "attached" {
			v = escapeMD(v)
		}
		fmt.Fprintf(&b, "%s: %s\n", r.label, v)
	}
	fmt.Fprintf(&b, "\nProducts: %d · Contacts: %d",
		p.ProductCount, p.ContactCount)
	return b.String()
}

// HandleText routes a free-text reply to whichever admin builder is active.
func (h *AdminHandler) HandleText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	state, err := h.fsm.GetCurrentState(ctx, userID)
	if err != nil {
		return c.Send("Could not read the session. Try again in a moment.")
	}

	switch state {
	case fsm.StateCompanySetup:
		return h.handleOrgSetupStep(c, c.Text())
	case fsm.StateProductCreate:
		return h.handleProductCreateStep(c, c.Text())
	case fsm.StateProductReview:
		return h.handleProductReviewText(c, c.Text())
	case fsm.StateProductPaste:
		return h.HandleProductPasteText(c)
	case fsm.StateProductRawEdit:
		return h.HandleProductRawEditText(c)
	case fsm.StateProductImage:
		return h.handleProductImageText(c, c.Text())
	case fsm.StateOrgEditField:
		return h.handleOrgEditFieldStep(c, ctx, c.Text())
	case fsm.StateProductEditField:
		return h.handleProductEditFieldStep(c, ctx, c.Text())
	default:
		return nil
	}
}
