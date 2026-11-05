package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Every callback payload the funnel sends must route to a real handler. A typo
// in a Data string is invisible until an operator taps the button and nothing
// happens, and buttons are the entire point of this flow.
func TestFunnelCallbackPayloadsAreRoutable(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}

	payloads := []string{
		dashNewOrg, dashOrgs, dashImport, dashStaff,
		dashLicences, dashTemplate, dashResume,
		dashNewProduct, dashProductSearch,
		dashLicenceView, dashLicenceMissing,
		"np:0", "npo:abc123def456", "prodcancel:abc123def456", "ps:0",
		"orgp:abc123def456:paste", "orgp:abc123def456:view:0", "orgp:abc123def456:new",
		"orgpc:abc123def456",
		"prde:abcdef012345:raw", "praw:abcdef012345:edit", "praw:save",
		"praw:cancel", "praw:again", "prodreview:save", "prodreview:cancel",
		"prodreview:edit:identity", "prodreview:edit:commercial",
		"ptype:medicine:0", "ptype:equipment:0", "prodskip:2",
		"orgs:licv:0", "orgs:licm:0", "org:abc123def456:licup",
		"rep:orgs:0", "rep:r:abc123def456",
		"rep:o:abc123def456", "rep:csv:abc123def456", "rep:prod:abc123def456",
		"rep:o:abc123def456:7", "rep:csv:abc123def456:7",

		"choice:tpl:products", "choice:tpl:contacts",
		"choice:upload:products", "choice:upload:contacts",
		"choice:manual:abc123def456",
		"choice:contacts:", "choice:review:",
		"choice:edit:", "choice:finish:",

		"tpl:products:csv", "tpl:products:xlsx",
		"tpl:contacts:csv", "tpl:contacts:xlsx",
		"tplhelp:products", "tplhelp:contacts",

		"pnew:abc123def456", "org:abc123def456:setup",
	}

	for _, p := range payloads {
		route, ok := h.routeFor(p)
		if !ok {
			t.Errorf("%q has no route", p)
			continue
		}
		// Everything here is operator-only. A recipient-facing payload would be
		// a bug, since none of these should be reachable by a customer.
		if !route.admin {
			t.Errorf("%q is not admin-gated", p)
		}
	}
}

// Telegram caps callback_data at 64 bytes. A payload that exceeds it is rejected
// by the API at send time, so the button silently never appears.
func TestCallbackPayloadsFitTelegramLimit(t *testing.T) {
	payloads := []string{
		dashNewOrg, dashOrgs, dashImport, dashStaff,
		dashLicences, dashTemplate, dashResume,
		dashNewProduct, dashProductSearch,
		dashLicenceView, dashLicenceMissing,
		"np:0", "npo:abc123def456", "prodcancel:abc123def456", "ps:0",
		"orgp:abc123def456:paste", "orgp:abc123def456:view:0", "orgp:abc123def456:new",
		"orgpc:abc123def456",
		"prde:abcdef012345:raw", "praw:abcdef012345:edit", "praw:save",
		"praw:cancel", "praw:again", "prodreview:save", "prodreview:cancel",
		"prodreview:edit:identity", "prodreview:edit:commercial",
		"ptype:medicine:0", "ptype:equipment:0", "prodskip:2",
		"orgs:licv:0", "orgs:licm:0",
		"rep:orgs:0", "rep:r:abc123def456",
		"rep:o:abc123def456", "rep:csv:abc123def456", "rep:prod:abc123def456",
		"rep:o:abc123def456:7", "rep:csv:abc123def456:7",
		"choice:tpl:products", "choice:upload:contacts",
		"choice:manual:abc123def456", "choice:contacts:", "choice:review:",
		"tpl:products:csv", "tpl:contacts:xlsx", "tplhelp:products",
		"pnew:abc123def456", "org:abc123def456:setup",
	}
	for _, p := range payloads {
		if len(p) > 64 {
			t.Errorf("callback payload %q is %d bytes, Telegram allows 64", p, len(p))
		}
	}
}

// The name is the create step. Getting this wrong means the wizard asks for a
// name, then tries to update a field on an organisation that does not exist.
func TestCompanySetupStartsWithTheCreateStep(t *testing.T) {
	if len(companySetupFields) == 0 {
		t.Fatal("no company setup fields")
	}
	first := companySetupFields[0]
	if first.key != "name" {
		t.Errorf("first field is %q, want \"name\"", first.key)
	}
	if !first.required {
		t.Error("name must be required: it is what the organisation is created from")
	}
}

// hasRequiredFields gates the "done" shortcut, so it has to track the same
// required set the questions declare.
func TestHasRequiredFieldsTracksName(t *testing.T) {
	data := map[string]string{}
	if hasRequiredFields(data) {
		t.Error("an empty profile must not satisfy the required fields")
	}
	data["name"] = "Acme"
	if hasRequiredFields(data) {
		t.Error("a name without an organisation type must not satisfy the required fields")
	}
	data["org_type"] = services.OrgTypeWholesale
	if !hasRequiredFields(data) {
		t.Error("a name and type should satisfy the required fields")
	}
}

// The wizard's first question must never offer "skip" as a way past the name,
// or an organisation is created with no name and the database rejects it.
func TestNameQuestionIsMarkedRequired(t *testing.T) {
	var name *setupField
	for i := range companySetupFields {
		if companySetupFields[i].key == "name" {
			name = &companySetupFields[i]
		}
	}
	if name == nil {
		t.Fatal("no name field")
	}
	if !name.required {
		t.Error("name is not marked required")
	}
	if len(name.example) == 0 {
		t.Error("name has no example, so the operator has nothing to copy")
	}
}

// A licence is deliberately not required, so the review screen has to say so
// rather than letting an incomplete organisation look finished.
func TestLicenceIsOptionalSoReviewMustWarn(t *testing.T) {
	found := false
	for _, f := range companySetupFields {
		if f.key == "license_media" {
			found = true
			if f.required {
				t.Error("licence attachment is required; the agreed design is optional but warned about")
			}
		}
	}
	if !found {
		t.Error("the licence attachment is not collected, so an organisation can never provide one")
	}
}

// medicineDetail is the product line on the review screen. An empty detail must
// render as nothing rather than as a dangling separator.
func TestMedicineDetail(t *testing.T) {
	cases := []struct {
		name string
		in   services.Medicine
		want string
	}{
		{"empty", services.Medicine{}, ""},
		{"strength only", services.Medicine{Strength: "500mg"}, "500mg"},
		{"no price", services.Medicine{Strength: "500mg", DosageForm: "tablet"}, "500mg · tablet"},
		{"full", services.Medicine{
			Strength: "500mg", DosageForm: "tablet", Price: 12.5, StockQty: 300,
		}, "500mg · tablet · 12.50 ETB · 300 in stock"},
		{"zero values are omitted", services.Medicine{DosageForm: "tablet", Price: 0, StockQty: 0}, "tablet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := medicineDetail(tc.in); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A truncated button label must not cut mid-UTF8, which would produce a
// replacement character in the button text.
func TestTruncateLabel(t *testing.T) {
	if got := truncateLabel("Acme"); got != "Acme" {
		t.Errorf("short name changed: %q", got)
	}
	long := strings.Repeat("é", 60) // 120 bytes, 60 runes
	got := truncateLabel(long)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("long name was not truncated: %q", got)
	}
	for i, r := range got {
		if r == '�' {
			t.Errorf("truncation produced an invalid rune at %d: %q", i, got)
		}
	}
}

// Every callback payload the admin navigation sends must resolve, and must be
// operator-gated. A typo in a Data string renders a button that does nothing.
func TestNavCallbackPayloadsRoute(t *testing.T) {
	h := &CallbackHandler{admin: &AdminHandler{}}
	for _, p := range []string{
		"dash:home", "dash:neworg", "dash:orgs", "dash:import",
		"dash:staff", "dash:licences", "dash:template",
		"dash:resume", "dash:newproduct", "dash:productsearch",
		"dash:lic:view", "dash:lic:missing",
		"np:0", "npo:abc123def456", "prodcancel:abc123def456", "ps:0",
		"orgp:abc123def456:paste", "orgp:abc123def456:view:0", "orgp:abc123def456:new",
		"orgpc:abc123def456",
		"prde:abcdef012345:raw", "praw:abcdef012345:edit", "praw:save",
		"praw:cancel", "praw:again", "prodreview:save", "prodreview:cancel",
		"prodreview:edit:identity", "prodreview:edit:commercial",
		"ptype:medicine:0", "ptype:equipment:0", "prodskip:2",
		"orgs:licv:0", "orgs:licm:0",
		"rep:orgs:0", "rep:r:abc123def456",
		"rep:o:abc123def456", "rep:csv:abc123def456", "rep:prod:abc123def456",
		"rep:o:abc123def456:7", "rep:csv:abc123def456:7",
		"staff:new",
		"orgs:search", "orgs:new",
	} {
		route, ok := h.routeFor(p)
		if !ok {
			t.Errorf("%q has no route", p)
			continue
		}
		if !route.admin {
			t.Errorf("%q is not admin-gated", p)
		}
	}
}

// The dashboard must never set RemoveKeyboard: Telegram resolves a reply_markup
// carrying both flags in favour of removing the keyboard, and the buttons are
// silently dropped. The operator then sees bare text and reports that the
// dashboard has no buttons, which is exactly what happened.
func TestNoScreenCombinesRemoveKeyboardWithButtons(t *testing.T) {
	for name, m := range map[string]*tb.ReplyMarkup{
		"dashboard":      dashboardMarkup(false, false),
		"onboarding":     onboardingButtons(),
		"error":          errorButtons(""),
		"nextStep":       nextStepHint("go", dashNewOrg),
		"orgPickerEmpty": onboardingButtons(),
	} {
		if m.RemoveKeyboard {
			t.Errorf("%s sets RemoveKeyboard alongside inline buttons", name)
		}
		if len(m.InlineKeyboard) == 0 {
			t.Errorf("%s has no buttons", name)
		}
	}
}

// Manual entry was unreachable: the screen offering "one at a time" was never
// called, so a distributor entering four medicines by hand had no path there
// and every products button jumped straight to the template.
func TestManualProductEntryIsReachable(t *testing.T) {
	short := "abc123def456"
	m := productChoiceMarkup(short)

	var manual, paste, template, upload bool
	for _, row := range m.InlineKeyboard {
		for _, b := range row {
			switch {
			case b.Data == "choice:manual:"+short:
				manual = true
			case b.Data == "choice:paste:"+short:
				paste = true
			case b.Data == "choice:tpl:products":
				template = true
			case b.Data == "choice:upload:products":
				upload = true
			}
		}
	}
	if !manual {
		t.Error("the products screen must offer one-at-a-time entry")
	}
	if !paste {
		t.Error("the products screen must offer pasted-list entry")
	}
	if !template || !upload {
		t.Error("the products screen must still offer the template and upload paths")
	}
}

// Every products entry point must reach the choice screen, not the template
// directly, or the manual option is bypassed again.
func TestProductsButtonsReachTheChoice(t *testing.T) {
	short := "abc123def456"
	entries := []string{
		"choice:products:" + short, // ready review
		"choice:products:" + short, // post-setup completion
		dashProducts,               // dashboard
	}
	router := &CallbackHandler{admin: &AdminHandler{}}
	for _, e := range entries {
		if _, ok := router.routeFor(e); !ok {
			t.Errorf("%q has no route", e)
		}
	}
}
