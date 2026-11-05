package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The funnel after an organisation exists: products, then contacts, then a
// ready review that hands off to composing.
//
// Each stage is skippable and every stage is reachable again from the review,
// so an operator who only has a spreadsheet is never forced through a
// one-question-at-a-time dialogue they did not ask for.

const (
	choiceTemplate = "choice:tpl:"
	choiceUpload   = "choice:upload:"
	choiceManual   = "choice:manual:"
	choiceContacts = "choice:contacts:"
	choiceReview   = "choice:review:"
	choiceProduct  = "choice:products:"
	choiceFinish   = "choice:finish:"
	choiceEdit     = "choice:edit:"
)

// stageProducts and stageContacts are the two onboarding stages, tracked as a
// value so the review screen can say which one an operator is returning to.
const (
	stageProducts = "products"
	stageContacts = "contacts"
)

// handleOnboardingChoice routes the funnel's buttons.
func (h *AdminHandler) handleOnboardingChoice(c tb.Context, data string) error {
	ctx := context.Background()
	parts := strings.SplitN(strings.TrimPrefix(data, "choice:"), ":", 2)
	if len(parts) != 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad request", ShowAlert: true})
	}
	action, arg := parts[0], parts[1]

	respond := func() error { return c.Respond(&tb.CallbackResponse{}) }

	switch action {
	case "tpl":
		if err := respond(); err != nil {
			return err
		}
		kind := templateProducts
		if arg == string(templateContacts) {
			kind = templateContacts
		}
		return h.renderFormatChooser(c, kind)

	case "upload":
		if err := respond(); err != nil {
			return err
		}
		org, ok := h.orgFor(ctx, c)
		if !ok {
			return h.noOrgMessage(c)
		}
		what := "products"
		if arg == string(templateContacts) {
			what = "contacts"
		}
		return c.Send(fmt.Sprintf("📥 *Upload %s*\n\nSend the %s file here as an attachment.\n"+
			"I will show you exactly what would be written before anything is saved.\n\n"+
			"Current organisation: *%s*", what, what, escapeMD(org.Name)), tb.ModeMarkdown)

	case "manual":
		if err := respond(); err != nil {
			return err
		}
		return h.startProductCreate(c, arg)

	case "paste":
		if err := respond(); err != nil {
			return err
		}
		comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), arg)
		if err != nil {
			return c.Send("That organisation is no longer available. Press the button again.",
				errorButtons(dashHome), tb.ModeMarkdown)
		}
		return h.startProductPaste(c, comp)

	case "review":
		if err := respond(); err != nil {
			return err
		}
		return h.renderReadyReview(c, ctx)

	case "products":
		// A specific organisation was carried in the payload.
		if err := respond(); err != nil {
			return err
		}
		comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), arg)
		if err != nil {
			return c.Send("That organisation is no longer available. Press the button again.",
				errorButtons(dashHome), tb.ModeMarkdown)
		}
		return h.renderProductChoice(c, comp)

	case "productsAny":
		// No organisation carried, so offer a picker rather than guessing.
		if err := respond(); err != nil {
			return err
		}
		return h.renderProductOrgPicker(c, ctx)

	case "contacts":
		if err := respond(); err != nil {
			return err
		}
		return h.renderContactsChoice(c, ctx)

	case "edit":
		if err := respond(); err != nil {
			return err
		}
		org, ok := h.orgFor(ctx, c)
		if !ok {
			return h.noOrgMessage(c)
		}
		return h.startCompanySetup(c, org.ID)

	case "finish":
		if err := respond(); err != nil {
			return err
		}
		h.fsm.ClearState(ctx, c.Sender().ID)
		return c.Send("✅ Done. Press *New organisation* on the dashboard to start another, "+
			"or *Continue setup* to come back to this one.", tb.ModeMarkdown)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown action", ShowAlert: true})
}

// renderFormatChooser offers both encodings side by side.
//
// CSV opens anywhere; XLSX is what most office staff actually use, and excelize
// is already a dependency because the importer reads workbooks.
func (h *AdminHandler) renderFormatChooser(c tb.Context, kind templateKind) error {
	title := "📦 *Products template*"
	note := "Fill it in and send the file back. I will preview it before importing."
	if kind == templateContacts {
		title = "👥 *Contacts template*"
		note = "Fill it in and send the file back.\n\n" +
			"Consent is never changed by a file: a contact who opted out stays opted out."
	}
	return Screen{
		Text:   title + "\n\n" + note,
		Markup: formatChooserMarkup(kind),
	}.Send(c)
}

// formatChooserMarkup is separate from the text so the screen contract can be
// checked without a Telegram connection.
func formatChooserMarkup(kind templateKind) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "📄 CSV", Data: "tpl:" + string(kind) + ":csv"},
		tb.Btn{Text: "📊 Excel", Data: "tpl:" + string(kind) + ":xlsx"},
	)
	inlineRow(m, backRow()...)
	return m
}

// renderProductChoice asks how the operator wants to add products, and is the
// single destination for every "Products" button.
//
// It existed but nothing called it, so the "one at a time" option lived in dead
// code: manual entry was reachable only by typing "/product new <org>". Every
// products button used to jump straight to the template instead, so a
// distributor entering four medicines by hand had no path there at all.
//
// The organisation is made active on the way in, so the builder, the upload
// path and the product list all know which catalogue is meant without the
// operator repeating it.
func (h *AdminHandler) renderProductChoice(c tb.Context, org *services.Company) error {
	ctx := context.Background()
	if org == nil {
		return h.renderProductOrgPicker(c, ctx)
	}
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(org.ID))

	markup := productChoiceMarkup(services.ShortID(org.ID))

	return Screen{
		Text: fmt.Sprintf(
			"📦 *Products for %s*\n\n"+
				"*One at a time* is quickest for a handful of medicines.\n"+
				"*Paste a list* is quickest when you already have product text in a chat.\n"+
				"*A template* is quickest for a catalogue you already have in a spreadsheet.\n"+
				"*Upload a file* works too. Everything is shown to you before it is written.",
			escapeMD(org.Name)),
		Markup: markup,
	}.Send(c)
}

// renderProductOrgPicker is the Products screen when no organisation has been
// chosen yet, so the entry point is reachable from the dashboard too.
func (h *AdminHandler) renderProductOrgPicker(c tb.Context, ctx context.Context) error {
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: h.workspaceID(c), Limit: 50,
	})
	if err != nil {
		return Screen{Text: "❌ Could not load organisations.", Markup: errorButtons(dashHome)}.Send(c)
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
			Data: "choice:products:" + services.ShortID(o.ID),
		})
	}
	inlineRow(markup, backRow()...)

	return Screen{
		Text:   "📦 *Which organisation are the products for?*",
		Markup: markup,
	}.Send(c)
}

// renderContactsChoice is the contacts stage, mirroring the products stage.
func (h *AdminHandler) renderContactsChoice(c tb.Context, ctx context.Context) error {
	org, ok := h.orgFor(ctx, c)
	if !ok {
		return h.noOrgMessage(c)
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📄 Get a template", Data: "choice:tpl:contacts"},
		tb.Btn{Text: "📥 Upload a file", Data: "choice:upload:contacts"},
	)
	inlineRow(markup,
		tb.Btn{Text: "✅ Done — show me the summary", Data: "choice:review:"},
	)

	return c.Send(fmt.Sprintf(
		"👥 *Contacts for %s*\n\n"+
			"Contacts are the pharmacies and customers you message.\n\n"+
			"📄 Get a template  ·  📥 Upload a file",
		escapeMD(org.Name)), markup, tb.ModeMarkdown)
}

// renderReadyReview is the single screen the whole funnel is aimed at: what
// exists, what is missing, and the two things worth doing next.
func (h *AdminHandler) renderReadyReview(c tb.Context, ctx context.Context) error {
	org, ok := h.orgFor(ctx, c)
	if !ok {
		return h.noOrgMessage(c)
	}
	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), org.ID)
	if err != nil {
		return c.Send("❌ Could not load the organisation: " + err.Error())
	}

	medicines, _ := h.supabase.ListMedicines(ctx, org.ID, 5)
	products := profile.ProductCount

	var b strings.Builder
	fmt.Fprintf(&b, "📋 *%s*\n\n", escapeMD(profile.Name))
	fmt.Fprintf(&b, "Products: %d", products)
	if products > 0 {
		b.WriteString("\n")
		for _, m := range medicines {
			line := fmt.Sprintf("  • %s", escapeMD(m.Name))
			if detail := medicineDetail(m); detail != "" {
				line += " — " + detail
			}
			b.WriteString(line + "\n")
		}
		if products > len(medicines) {
			fmt.Fprintf(&b, "  … %d more\n", products-len(medicines))
		}
	}
	fmt.Fprintf(&b, "\nContacts: %d", profile.ContactCount)

	if profile.LicenseMediaID == nil || strings.TrimSpace(*profile.LicenseMediaID) == "" {
		b.WriteString("\n\n⚠️ No licence document on file. Add one before the organisation starts trading.")
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📦 Products", Data: "choice:products:" + services.ShortID(profile.ID)},
		tb.Btn{Text: "👥 Contacts", Data: "choice:contacts:"},
	)
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit details", Data: "choice:edit:"},
		tb.Btn{Text: "✅ Done", Data: "choice:finish:"},
	)

	footer := "\n\nUse *Products* or *Contacts* to finish this organisation's profile, or *Done* to return."
	return c.Send(b.String()+footer, markup, tb.ModeMarkdown)
}

func medicineDetail(m services.Medicine) string {
	var parts []string
	if m.Strength != "" {
		parts = append(parts, m.Strength)
	}
	if m.DosageForm != "" {
		parts = append(parts, m.DosageForm)
	}
	if p := services.PriceText(m.Price); p != "" {
		parts = append(parts, p)
	}
	if s := services.StockText(m.StockQty); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, " · ")
}

// sendNoActiveOrg explains the one situation where the funnel cannot continue:
// the operator has no organisation selected. The staged import path and the
// builders both resolve the organisation the same way, so a clear message here
// saves repeating the failure at every later step.
func (h *AdminHandler) sendNoActiveOrg() error {
	return errors.New("no organisation selected")
}

func (h *AdminHandler) noOrgMessage(c tb.Context) error {
	return c.Send("I do not know which organisation this is for.\n\n"+
		"Open one from *Organisations* on the dashboard, or use "+
		"`/org setup <org>` and `/product new <org>`.", tb.ModeMarkdown)
}

// productChoiceMarkup is separate from the prose so the three paths can be
// asserted without a Telegram connection.
func productChoiceMarkup(short string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "✍️ One at a time", Data: "choice:manual:" + short},
		tb.Btn{Text: "📋 Paste a list", Data: "choice:paste:" + short},
	)
	inlineRow(m,
		tb.Btn{Text: "📄 Get a template", Data: "choice:tpl:products"},
		tb.Btn{Text: "📥 Upload a file", Data: "choice:upload:products"},
	)
	inlineRow(m,
		tb.Btn{Text: "👥 Contacts next", Data: "choice:contacts:"},
		homeButton(),
	)
	return m
}
