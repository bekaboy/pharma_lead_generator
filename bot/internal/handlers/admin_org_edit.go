package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// One organisation field at a time.
//
// The card shows values; this screen turns each one into a button, so an
// operator corrects a typo by tapping the value that is wrong instead of
// remembering the `/org <id> set <column>` syntax.

type orgEditField struct {
	key   string
	label string
	value func(*services.CompanyProfile) string
}

var orgEditFields = []orgEditField{
	{key: "name", label: "Name", value: func(p *services.CompanyProfile) string { return p.Name }},
	{key: "org_type", label: "Type", value: func(p *services.CompanyProfile) string { return services.OrgTypeLabel(p.OrgType) }},
	{key: "address", label: "Address", value: func(p *services.CompanyProfile) string { return p.Address }},
	{key: "phone", label: "Phone", value: func(p *services.CompanyProfile) string { return p.Phone }},
	{key: "tin_number", label: "TIN number", value: func(p *services.CompanyProfile) string { return p.TINNumber }},
}

func orgEditFieldByKey(key string) (orgEditField, bool) {
	for _, f := range orgEditFields {
		if f.key == key {
			return f, true
		}
	}
	return orgEditField{}, false
}

// showOrgEditMenu lists the editable fields with their current values.
func (h *AdminHandler) showOrgEditMenu(c tb.Context, companyID string) error {
	ctx := context.Background()

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), companyID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	short := services.ShortID(profile.ID)
	markup := &tb.ReplyMarkup{}
	for _, f := range orgEditFields {
		value := strings.TrimSpace(f.value(profile))
		if value == "" {
			value = "not set"
		}
		inlineRow(markup, tb.Btn{
			Text: f.label + ": " + truncateLabel(value),
			Data: "orge:" + short + ":" + f.key,
		})
	}
	inlineRow(markup,
		tb.Btn{Text: "📄 Licence", Data: "org:" + short + ":lic"},
		tb.Btn{Text: "↩ Back", Data: "org:" + short + ":view"},
	)

	return c.Send(fmt.Sprintf("✏️ *Edit %s*\n\nChoose the field to change.",
		escapeMD(profile.Name)), markup, tb.ModeMarkdown)
}

// startOrgEditField asks for one field's new value and remembers which field is
// being edited in the FSM, so the answer arrives with its context attached.
func (h *AdminHandler) startOrgEditField(c tb.Context, companyID, key string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	field, ok := orgEditFieldByKey(key)
	if !ok {
		return c.Send("That field cannot be edited from here.")
	}
	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), companyID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}

	data := map[string]string{
		"company_id": profile.ID,
		"org_short":  services.ShortID(profile.ID),
		"field":      field.key,
	}
	if err := h.fsm.SetState(ctx, userID, fsm.StateOrgEditField, data, 0); err != nil {
		return c.Send("❌ Could not start editing: " + err.Error())
	}
	return h.promptOrgEditField(c, ctx, userID, &services.FSMState{
		State: fsm.StateOrgEditField, Data: data,
	})
}

// promptOrgEditField re-asks the current question. It is shared by the first
// prompt and by Resume so both show the same text and keyboard.
func (h *AdminHandler) promptOrgEditField(c tb.Context, ctx context.Context, userID int64, state *services.FSMState) error {
	companyID := state.Data["company_id"]
	field, ok := orgEditFieldByKey(state.Data["field"])
	if !ok {
		h.fsm.ClearState(ctx, userID)
		return c.Send("That edit expired. Open the organisation again.")
	}
	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), companyID)
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Could not load that organisation.")
	}

	current := strings.TrimSpace(field.value(profile))
	if current == "" {
		current = "_not set_"
	} else {
		current = escapeMD(current)
	}

	msg := fmt.Sprintf("✏️ *%s*\n\nCurrent: %s\n\nSend the new value.\n"+
		"Send `-` to clear it, or `cancel` to stop.", field.label, current)
	if field.key == "org_type" {
		markup := &tb.ReplyMarkup{}
		for _, choice := range services.OrgTypeOptions() {
			inlineRow(markup, tb.Btn{Text: services.OrgTypeLabel(choice), Data: "orgt:" + choice})
		}
		return c.Send(msg+"\n\nTap a type or type it.", markup, tb.ModeMarkdown)
	}
	return c.Send(msg, adminPromptKeyboard(""), tb.ModeMarkdown)
}

// handleOrgTypeCallback applies a tapped organisation type, from either the
// wizard or the edit prompt. Both write the same column, so the validation and
// the follow-up differ only in which question comes next.
func (h *AdminHandler) handleOrgTypeCallback(c tb.Context, data string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	parts := strings.Split(data, ":")
	if len(parts) < 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	orgType := strings.ToLower(parts[1])
	if !services.ValidOrgType(orgType) {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown organisation type", ShowAlert: true})
	}

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Respond(&tb.CallbackResponse{Text: "This has expired; open the organisation again.", ShowAlert: true})
	}

	companyID := state.Data["company_id"]
	if companyID == "" {
		return c.Respond(&tb.CallbackResponse{Text: "Start with the organisation name first.", ShowAlert: true})
	}

	switch state.State {
	case fsm.StateCompanySetup:
		if state.Step != setupFieldIndex("org_type") {
			return c.Respond(&tb.CallbackResponse{Text: "That question is not open.", ShowAlert: true})
		}
		if _, err := h.supabase.UpdateCompanyProfile(ctx, h.workspaceID(c), companyID, userID, map[string]string{
			"org_type": orgType,
		}); err != nil {
			return c.Respond(&tb.CallbackResponse{Text: "❌ " + err.Error()})
		}
		if err := c.Respond(&tb.CallbackResponse{Text: services.OrgTypeLabel(orgType)}); err != nil {
			return err
		}

		state.Data["org_type"] = orgType
		next := state.Step + 1
		if err := h.fsm.SetState(ctx, userID, fsm.StateCompanySetup, state.Data, next); err != nil {
			return c.Send("❌ Could not save your progress: " + err.Error())
		}
		if next >= len(companySetupFields) {
			return h.finishCompanySetup(c, ctx, userID, companyID, state.Data["org_short"], "")
		}
		return c.Send(nextSetupQuestion(next), setupQuestionKeyboard(next), tb.ModeMarkdown)

	case fsm.StateOrgEditField:
		if state.Data["field"] != "org_type" {
			return c.Respond(&tb.CallbackResponse{Text: "That field is not open.", ShowAlert: true})
		}
		if _, err := h.supabase.UpdateCompanyProfile(ctx, h.workspaceID(c), companyID, userID, map[string]string{
			"org_type": orgType,
		}); err != nil {
			return c.Respond(&tb.CallbackResponse{Text: "❌ " + err.Error()})
		}
		h.fsm.ClearState(ctx, userID)
		if err := c.Respond(&tb.CallbackResponse{Text: "Type updated"}); err != nil {
			return err
		}
		return h.showOrgProfile(c, &services.Company{ID: companyID})
	}

	return c.Respond(&tb.CallbackResponse{Text: "Nothing to update", ShowAlert: true})
}

// handleOrgEditFieldStep consumes the typed value for the field named in the
// session. The field comes from the stored state, never from the message, so a
// reply cannot be applied to a field the operator did not choose.
func (h *AdminHandler) handleOrgEditFieldStep(c tb.Context, ctx context.Context, text string) error {
	userID := c.Sender().ID

	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return c.Send("That edit expired. Open the organisation again.")
	}
	companyID := state.Data["company_id"]
	field, ok := orgEditFieldByKey(state.Data["field"])
	if !ok || companyID == "" {
		h.fsm.ClearState(ctx, userID)
		return c.Send("That edit expired. Open the organisation again.")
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
	if field.key == "name" && value == "" {
		return c.Send("❌ Name cannot be empty. Send the new name, or `cancel` to stop.")
	}
	if field.key == "org_type" && strings.TrimSpace(value) == "" {
		return c.Send("❌ Organisation type is required. Choose wholesale or import, or `cancel` to stop.")
	}
	if field.key == "org_type" && !services.ValidOrgType(value) {
		return c.Send(fmt.Sprintf("❌ Choose %s or %s, or send `cancel` to stop.",
			services.OrgTypeLabel(services.OrgTypeWholesale),
			services.OrgTypeLabel(services.OrgTypeImport)))
	}
	if len(value) > 2000 {
		return c.Send("❌ That is too long (max 2000 characters).")
	}

	if _, err := h.supabase.UpdateCompanyProfile(ctx, h.workspaceID(c), companyID, userID, map[string]string{
		field.key: value,
	}); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			h.fsm.ClearState(ctx, userID)
			return c.Send("That organisation no longer exists.")
		}
		return c.Send("❌ Could not save " + field.label + ": " + err.Error())
	}

	h.fsm.ClearState(ctx, userID)
	comp := &services.Company{ID: companyID}
	if err := c.Send("✅ " + field.label + " updated."); err != nil {
		return err
	}
	return h.showOrgProfile(c, comp)
}

// atLicenceStep reports whether this sender is answering the licence question
// of this organisation's wizard. Used by the media router to finish the wizard
// when the file lands.
func (h *AdminHandler) atLicenceStep(ctx context.Context, userID int64, companyID string) bool {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return false
	}
	return state.State == fsm.StateCompanySetup &&
		state.Data["company_id"] == companyID &&
		state.Step == setupFieldIndex("license_media")
}

// awaitingLicenceUpload reports whether a file from this sender belongs to a
// licence prompt, either the setup wizard or the organisation card. A licence
// can be a JPG, which otherwise looks exactly like a product image.
func (h *AdminHandler) awaitingLicenceUpload(ctx context.Context, userID int64, companyID string) bool {
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil {
		return false
	}
	switch state.State {
	case fsm.StateCompanySetup:
		return state.Data["company_id"] == companyID &&
			state.Step == setupFieldIndex("license_media")
	case fsm.StateOrgLicenceUpload:
		return state.Data["company_id"] == companyID
	}
	return false
}

// clearLicenceUploadState drops the card-level upload prompt after the file
// lands or the operator navigates away. The setup wizard clears its own state
// when it finishes.
func (h *AdminHandler) clearLicenceUploadState(ctx context.Context, userID int64) {
	state, err := h.fsm.GetState(ctx, userID)
	if err == nil && state != nil && state.State == fsm.StateOrgLicenceUpload {
		h.fsm.ClearState(ctx, userID)
	}
}

// handleOrgLicenceUploadText lets the operator cancel the card-level upload
// prompt instead of being swallowed by the owner-flow text handler.
func (h *AdminHandler) handleOrgLicenceUploadText(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID
	state, err := h.fsm.GetState(ctx, userID)
	if err != nil || state == nil || state.State != fsm.StateOrgLicenceUpload {
		return c.Send("That licence upload has expired. Open the organisation again.")
	}
	if strings.EqualFold(strings.TrimSpace(text), "cancel") || isSkipToken(text) {
		h.fsm.ClearState(ctx, userID)
		return h.showOrgProfile(c, &services.Company{ID: state.Data["company_id"]})
	}
	short := state.Data["org_short"]
	if short == "" {
		short = services.ShortID(state.Data["company_id"])
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "❌ Cancel", Data: "org:" + short + ":lic"})
	return c.Send("📎 Attach the licence as a PDF, JPG or PNG using the attachment button.\n\n"+
		"Send `-` to cancel.", markup, tb.ModeMarkdown)
}

func (h *AdminHandler) setOrgLicenceUploadState(ctx context.Context, userID int64, companyID string) error {
	return h.fsm.SetState(ctx, userID, fsm.StateOrgLicenceUpload, map[string]string{
		"company_id": companyID,
		"org_short":  services.ShortID(companyID),
	}, 0)
}

func (h *AdminHandler) startOrgLicenceUpload(c tb.Context, comp *services.Company) error {
	ctx := context.Background()
	if h.r2 == nil {
		return c.Send("⚠️ File storage is not configured on this server, so uploads are unavailable.")
	}
	h.clearLicenceUploadState(ctx, c.Sender().ID)
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(comp.ID))
	if err := h.setOrgLicenceUploadState(ctx, c.Sender().ID, comp.ID); err != nil {
		return c.Send("❌ Could not start the upload: " + err.Error())
	}
	markup := &tb.ReplyMarkup{}
	inlineRow(markup, tb.Btn{Text: "❌ Cancel", Data: "org:" + services.ShortID(comp.ID) + ":lic"})
	return c.Send("📎 *Licence document*\n\nAttach a PDF, JPG or PNG using the attachment button.\n\nSend `-` to cancel.",
		markup, tb.ModeMarkdown)
}

func formatLicenceDate(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "not set"
	}
	return t.Format("02 Jan 2006")
}

func (h *AdminHandler) sendOrgLicence(c tb.Context, comp *services.Company) error {
	ctx := context.Background()

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Send("Could not load that organisation.")
	}
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(profile.ID))
	h.clearLicenceUploadState(ctx, c.Sender().ID)

	docs, docsErr := h.supabase.LicencesForCompany(ctx, profile.ID)
	document := "missing"
	if docsErr != nil {
		document = "could not be read"
	} else if len(docs) > 0 {
		document = fmt.Sprintf("attached (%d)", len(docs))
	}

	orgType := services.OrgTypeLabel(profile.OrgType)
	if orgType == "" {
		orgType = "not set"
	}
	tin := strings.TrimSpace(profile.TINNumber)
	if tin == "" {
		tin = "not set"
	}
	licenseNumber := strings.TrimSpace(profile.LicenseNumber)
	if licenseNumber == "" {
		licenseNumber = "not set"
	}
	licenseType := strings.TrimSpace(profile.LicenseType)
	if licenseType == "" {
		licenseType = "not set"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📄 *Licence — %s*\n\n", escapeMD(profile.Name))
	fmt.Fprintf(&sb, "Type: %s\n", escapeMD(orgType))
	fmt.Fprintf(&sb, "TIN: %s\n", escapeMD(tin))
	fmt.Fprintf(&sb, "Licence number: %s\n", escapeMD(licenseNumber))
	fmt.Fprintf(&sb, "Licence type: %s\n", escapeMD(licenseType))
	fmt.Fprintf(&sb, "Issued: %s\n", formatLicenceDate(profile.LicenseIssuedAt))
	fmt.Fprintf(&sb, "Expires: %s\n", formatLicenceDate(profile.LicenseExpiresAt))
	fmt.Fprintf(&sb, "Document: %s", document)
	header := sb.String()

	short := services.ShortID(profile.ID)
	markup := &tb.ReplyMarkup{}
	if h.r2 != nil {
		inlineRow(markup, tb.Btn{Text: "📎 Upload / replace", Data: "org:" + short + ":licup"})
	}
	inlineRow(markup,
		tb.Btn{Text: "↩ Back", Data: "org:" + short + ":view"},
		homeButton(),
	)

	if h.r2 == nil {
		return c.Send(header+"\n\n⚠️ File storage is not configured, so no document can be sent or uploaded.",
			markup, tb.ModeMarkdown)
	}
	if docsErr != nil {
		return c.Send(header+"\n\nCould not read the stored documents.", markup, tb.ModeMarkdown)
	}
	if len(docs) == 0 {
		_ = h.setOrgLicenceUploadState(ctx, c.Sender().ID, profile.ID)
		return c.Send(header+"\n\n_No licence document on file._\n\nAttach a PDF, JPG or PNG now and it will be stored.",
			markup, tb.ModeMarkdown)
	}

	if err := c.Send(header, markup, tb.ModeMarkdown); err != nil {
		return err
	}

	// Oldest first, so the most recent document is the last one on screen.
	for i := len(docs) - 1; i >= 0; i-- {
		doc := docs[i]
		data, contentType, err := h.r2.Get(ctx, doc.ObjectKey)
		if err != nil {
			if err := c.Send(fmt.Sprintf("⚠️ Could not read %s from storage.", doc.FileName)); err != nil {
				return err
			}
			continue
		}
		if contentType == "" {
			contentType = doc.MIMEType
		}
		caption := fmt.Sprintf("Uploaded %s", doc.CreatedAt.Format("02 Jan 2006"))
		if strings.HasPrefix(contentType, "image/") {
			if err := c.Send(&tb.Photo{
				File:    tb.FromReader(bytes.NewReader(data)),
				Caption: caption,
			}); err != nil {
				return err
			}
			continue
		}
		if err := c.Send(&tb.Document{
			File:     tb.FromReader(bytes.NewReader(data)),
			FileName: doc.FileName,
			MIME:     contentType,
			Caption:  caption,
		}); err != nil {
			return err
		}
	}
	return nil
}

// confirmOrgDelete asks the one question that must not be assumed.
func (h *AdminHandler) confirmOrgDelete(c tb.Context, comp *services.Company) error {
	short := services.ShortID(comp.ID)
	warning := "This removes the organisation, its products, contacts and licences."

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "🗑 Yes, delete", Data: "orgd:" + short + ":yes"},
		tb.Btn{Text: "Cancel", Data: "orgd:" + short + ":no"},
	)
	return c.Send(fmt.Sprintf("Are you sure you want to delete *%s*?\n\n%s\n\nThis cannot be undone.",
		escapeMD(comp.Name), warning), markup, tb.ModeMarkdown)
}

// deleteOrg executes the confirmed hard delete and cleans up stored files after
// the database says the rows are gone.
func (h *AdminHandler) deleteOrg(c tb.Context, comp *services.Company) error {
	ctx := context.Background()
	userID := c.Sender().ID

	// Read the object keys before the rows that name them disappear.
	keys, _ := h.supabase.CompanyMediaKeys(ctx, comp.ID)

	if err := h.supabase.HardDeleteCompany(ctx, comp.ID, userID); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("That organisation no longer exists.")
		}
		return c.Send("❌ " + err.Error())
	}

	if h.r2 != nil {
		for _, key := range keys {
			_ = h.r2.Delete(ctx, key)
		}
	}

	return c.Send(fmt.Sprintf("🗑 *%s* deleted.", escapeMD(comp.Name)),
		nextStepHint("🏠 Dashboard", dashHome), tb.ModeMarkdown)
}
