package handlers

import (
	"fmt"
	"regexp"
	"strings"

	tb "gopkg.in/telebot.v4"
)

// Screen is a rendered message: the text and the keyboard, with no Telegram
// context attached.
//
// Rendering used to be fused to sending, which made the admin screens
// effectively untestable. A screen is only knowable correct by pressing its
// buttons in a live chat, and two shipped bugs proved how expensive that is:
//
//   - the dashboard set RemoveKeyboard alongside its inline buttons, so
//     Telegram discarded the buttons and the operator saw bare text;
//   - telebot's Inline assigns rather than appends, so every screen built with
//     one call per row kept only the last row.
//
// Both read as "the screen has no buttons", which is exactly what a test
// asserting "every screen has buttons" would have caught. Splitting the
// decision from the delivery is what makes that assertion possible.
type Screen struct {
	Text   string
	Markup *tb.ReplyMarkup
	// Chunk splits the text across messages when it exceeds Telegram's limit,
	// which the organisation and catalogue lists routinely do.
	Chunk bool
}

// NewScreen builds a screen with no keyboard. It exists so the contract checks
// can be applied uniformly; a screen without a keyboard is usually a mistake
// and Validate reports it.
func NewScreen(text string, rows ...[]tb.Btn) Screen {
	return Screen{Text: text, Markup: inlineRows(rows...)}
}

// Send delivers the screen. Chunked screens are split so an over-long list does
// not fail the whole send, which is what silently truncated org listings before.
func (s Screen) Send(c tb.Context) error {
	if s.Chunk {
		return SendChunked(c, s.Text, s.Markup)
	}
	return c.Send(s.Text, s.Markup)
}

// WithChunk marks the screen as needing to be split.
func (s Screen) WithChunk() Screen {
	s.Chunk = true
	return s
}

// ButtonCount reports how many buttons the screen carries, across all rows.
func (s Screen) ButtonCount() int {
	if s.Markup == nil {
		return 0
	}
	n := 0
	for _, row := range s.Markup.InlineKeyboard {
		n += len(row)
	}
	return n
}

// Dests returns every callback payload on the screen.
func (s Screen) Dests() []string {
	if s.Markup == nil {
		return nil
	}
	var out []string
	for _, row := range s.Markup.InlineKeyboard {
		for _, b := range row {
			if b.Data != "" {
				out = append(out, b.Data)
			}
		}
	}
	return out
}

// commandInText matches a backticked slash command in user-facing text, which
// is how a screen answers a button with syntax instead of with a next step.
var commandInText = regexp.MustCompile("`/[a-z][a-z0-9_/ -]*`")

// Validate reports everything wrong with a screen that can be checked without
// a Telegram connection.
//
// The rules are the ones that actually shipped as bugs, plus the dead end that
// the whole dashboard work set out to remove.
func (s Screen) Validate(name string) []string {
	var problems []string

	if strings.TrimSpace(s.Text) == "" {
		problems = append(problems, "screen has no text")
	}

	if s.ButtonCount() == 0 {
		// Not fatal: some replies are genuinely informational. The caller
		// decides, so this is reported rather than rejected.
		problems = append(problems, "screen has no buttons")
	}

	if s.Markup != nil && s.Markup.RemoveKeyboard && len(s.Markup.InlineKeyboard) > 0 {
		// Telegram drops the inline keyboard when remove_keyboard is also set,
		// so this combination renders as a bare message.
		problems = append(problems,
			"sets RemoveKeyboard with inline buttons; Telegram discards the buttons")
	}

	if len(s.Text) > telegramMessageLimit && !s.Chunk {
		problems = append(problems, fmt.Sprintf(
			"text is %d characters, over Telegram's %d limit, and is not marked for chunking",
			len(s.Text), telegramMessageLimit))
	}

	if cmds := commandInText.FindAllString(s.Text, -1); len(cmds) > 0 {
		problems = append(problems, fmt.Sprintf(
			"tells the operator to type %s instead of offering a button", strings.Join(cmds, ", ")))
	}

	for _, dest := range s.Dests() {
		if len(dest) > 64 {
			problems = append(problems, fmt.Sprintf(
				"callback payload %q is %d bytes; Telegram allows 64", dest, len(dest)))
		}
	}

	return problems
}

// ScreenCatalogue returns every screen that can be built without a database, so
// the contract can be checked in a unit test rather than by pressing buttons.
//
// A database-backed screen is covered by the source-level lint instead, which
// is why that exists: the lint reaches the handlers a live chat would.
func ScreenCatalogue() map[string]Screen {
	return map[string]Screen{
		"dashboard":         {Text: "🛠 Admin", Markup: dashboardMarkup(false, false)},
		"dashboardPending":  {Text: "⏳ 2 waiting", Markup: dashboardMarkup(false, true)},
		"dashboardResuming": {Text: "🛠 Admin", Markup: dashboardMarkup(true, false)},
		"orgsEmpty":         {Text: "🏢 No organisations yet.", Markup: onboardingButtons()},
		"errorNoRetry":      {Text: "❌ Could not load organisations.", Markup: errorButtons("")},
		"errorWithRetry":    {Text: "❌ Could not load organisations.", Markup: errorButtons(dashOrgs)},
		"licenceMenu":       {Text: "📄 Licences", Markup: licenceMenuMarkup()},
		"licencesEmpty":     {Text: "✅ Every organisation has a licence document.", Markup: nextStepHint("➕ New organisation", dashNewOrg)},
		"templateChooser":   {Text: "📊 Templates", Markup: templateChooserMarkup()},
		"importHelp":        {Text: "📥 Import", Markup: importHelpMarkup()},
		"formatChooser":     {Text: "📄 Products template", Markup: formatChooserMarkup(templateProducts)},
		"formatChooserCt":   {Text: "👥 Contacts template", Markup: formatChooserMarkup(templateContacts)},
		"staffEmpty":        {Text: "👥 No admins configured.", Markup: onboardingButtons()},
	}
}
