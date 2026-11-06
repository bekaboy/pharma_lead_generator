package handlers

import "testing"

// The help screen documents /org/new and /org/setup, but Telegram cannot
// deliver a command token containing a second slash: telebot's command regex
// is /(\w+), so the message falls through to the free-text handler. These
// cover the rewrite that keeps the documented spellings working, and the
// reserved-word check that routes them before the organisation lookup.

func TestOrgSubcommandReservesOnlyKnownWords(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"new", "Acme"}, "new"},
		{[]string{"NEW"}, "new"},
		{[]string{"find", "acme"}, "find"},
		{[]string{"setup", "abc123"}, "setup"},
		{[]string{"7b3c9e2d1f4a"}, ""},
		{[]string{"newco"}, ""},
		{nil, ""},
	}
	for _, tc := range cases {
		if got := orgSubcommand(tc.in); got != tc.want {
			t.Errorf("orgSubcommand(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeOrgAlias(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"/org/setup acme", "/org setup acme", true},
		{"/org/new Acme Pharmaceuticals PLC", "/org new Acme Pharmaceuticals PLC", true},
		{"/org/new", "/org new", true},
		{"/org", "", false},
		{"/orgs", "", false},
		{"/org new Acme", "", false},
		{"Acme", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeOrgAlias(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("normalizeOrgAlias(%q) = (%q, %v), want (%q, %v)",
				tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}
