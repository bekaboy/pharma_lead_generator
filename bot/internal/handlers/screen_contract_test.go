package handlers

import (
	"strings"
	"testing"

	tb "gopkg.in/telebot.v4"
)

// The whole point of splitting a Screen out of its handler: the contract can be
// checked in a unit test instead of by pressing buttons in a live chat.
//
// Two screens shipped with no visible buttons, for two different reasons, and
// neither was caught. The rules below are exactly those failures plus the dead
// ends the dashboard work set out to remove.
func TestEveryScreenSatisfiesTheContract(t *testing.T) {
	for name, screen := range ScreenCatalogue() {
		t.Run(name, func(t *testing.T) {
			problems := screen.Validate(name)
			// A screen with no buttons is reported rather than rejected, because
			// some replies are informational. None of the admin screens are.
			for _, p := range problems {
				if strings.HasPrefix(p, "screen has no buttons") {
					t.Errorf("%s: %s", name, p)
					continue
				}
				t.Errorf("%s: %s", name, p)
			}
		})
	}
}

// Every button on a screen must lead somewhere. A typo in callback data renders
// a button that silently does nothing, and there is no way to notice from a
// log unless the button is pressed.
func TestEveryScreenButtonIsRoutable(t *testing.T) {
	router := &CallbackHandler{admin: &AdminHandler{}}

	for name, screen := range ScreenCatalogue() {
		t.Run(name, func(t *testing.T) {
			for _, dest := range screen.Dests() {
				route, ok := router.routeFor(dest)
				if !ok {
					t.Errorf("%s: button %q has no handler", name, dest)
					continue
				}
				if !route.admin {
					t.Errorf("%s: button %q is reachable by a non-admin", name, dest)
				}
			}
		})
	}
}

// A screen that sends the operator away with no route back is a dead end. The
// dashboard and the onboarding screens must offer a way home; the others are
// reached from the dashboard so a back button is what makes them navigable.
func TestNavigationScreensOfferAWayBack(t *testing.T) {
	back := "dash:home"
	for _, name := range []string{
		"orgsEmpty", "errorWithRetry", "licenceMenu", "licencesEmpty",
		"templateChooser", "importHelp", "formatChooser", "formatChooserCt",
	} {
		found := false
		for _, dest := range ScreenCatalogue()[name].Dests() {
			if dest == back {
				found = true
			}
		}
		if !found {
			t.Errorf("%s has no way back to the dashboard", name)
		}
	}
}

// The dashboard is the screen the whole funnel is aimed at, so it gets its own
// assertion on shape as well as content.
func TestDashboardIsThePrimaryScreen(t *testing.T) {
	s := ScreenCatalogue()["dashboard"]
	if got := len(s.Markup.InlineKeyboard); got != 5 {
		t.Errorf("dashboard has %d rows, want 5", got)
	}
	if s.ButtonCount() < 8 {
		t.Errorf("dashboard has %d buttons, want at least 8", s.ButtonCount())
	}
	// The single most important action must be first, because Telegram renders
	// the top-left button where the thumb lands.
	if s.Markup.InlineKeyboard[0][0].Data != dashNewOrg {
		t.Errorf("first dashboard button is %q, want the new-organisation action %q",
			s.Markup.InlineKeyboard[0][0].Data, dashNewOrg)
	}
}

// Screens must not tell the operator to type a command. That is the specific
// failure the dashboard work replaced: a button whose only effect was to print
// the syntax of a command.
func TestValidateCatchesCommandInstructions(t *testing.T) {
	bad := Screen{Text: "Start one with: `/missing acme`", Markup: dashboardMarkup(false, false)}
	if problems := bad.Validate("bad"); len(problems) == 0 {
		t.Error("a screen telling the operator to type a command must be reported")
	}
}

func TestValidateCatchesRemoveKeyboardConflict(t *testing.T) {
	m := dashboardMarkup(false, false)
	m.RemoveKeyboard = true
	bad := Screen{Text: "hello", Markup: m}

	var found bool
	for _, p := range bad.Validate("bad") {
		if strings.Contains(p, "RemoveKeyboard") {
			found = true
		}
	}
	if !found {
		t.Error("combining RemoveKeyboard with inline buttons must be reported")
	}
}

func TestValidateCatchesOversizeUnchunkedText(t *testing.T) {
	long := Screen{Text: strings.Repeat("x", telegramMessageLimit+10), Markup: dashboardMarkup(false, false)}
	var found bool
	for _, p := range long.Validate("long") {
		if strings.Contains(p, "chunking") {
			found = true
		}
	}
	if !found {
		t.Error("an over-long unchunked screen must be reported")
	}
	if problems := long.WithChunk().Validate("chunked"); len(problems) != 0 {
		t.Errorf("marking the screen chunked must clear the warning, got %v", problems)
	}
}

func TestValidateCatchesOversizeCallbackPayload(t *testing.T) {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "big", Data: strings.Repeat("x", 70)})
	bad := Screen{Text: "hello", Markup: m}
	var found bool
	for _, p := range bad.Validate("big") {
		if strings.Contains(p, "Telegram allows 64") {
			found = true
		}
	}
	if !found {
		t.Error("a callback payload over 64 bytes must be reported")
	}
}

func TestScreenHelpers(t *testing.T) {
	s := NewScreen("hello", []tb.Btn{{Text: "a", Data: "x"}})
	if s.ButtonCount() != 1 {
		t.Errorf("ButtonCount = %d, want 1", s.ButtonCount())
	}
	if got := s.Dests(); len(got) != 1 || got[0] != "x" {
		t.Errorf("Dests = %v", got)
	}
	if empty := (Screen{Text: "x"}).ButtonCount(); empty != 0 {
		t.Errorf("a nil-markup screen should report 0 buttons, got %d", empty)
	}
	if (Screen{}).Dests() != nil {
		t.Error("a nil-markup screen should report no destinations")
	}
}
