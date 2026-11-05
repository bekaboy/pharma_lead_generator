package services

import "testing"

func TestNormalizePageClampsUnsafeBounds(t *testing.T) {
	tests := []struct {
		name          string
		offset, limit int
		wantOffset    int
		wantLimit     int
	}{
		{"zero limit falls back to the page size", 0, 0, 0, DefaultPageSize},
		{"negative limit falls back", 0, -5, 0, DefaultPageSize},
		{"limit is capped", 0, 5000, 0, MaxPageSize},
		{"negative offset clamps to zero", -100, 10, 0, 10},
		{"valid values pass through", 16, 8, 16, 8},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotOffset, gotLimit := NormalizePage(tc.offset, tc.limit)
			if gotOffset != tc.wantOffset || gotLimit != tc.wantLimit {
				t.Fatalf("NormalizePage(%d,%d) = (%d,%d), want (%d,%d)",
					tc.offset, tc.limit, gotOffset, gotLimit, tc.wantOffset, tc.wantLimit)
			}
		})
	}
}

func TestPageNavigation(t *testing.T) {
	first := NewPage([]int{1, 2, 3}, 20, 0, 8)
	if first.HasPrev() {
		t.Error("first page must not have a previous")
	}
	if !first.HasNext() {
		t.Error("first of three pages must have a next")
	}
	if first.Number() != 1 || first.Count() != 3 {
		t.Errorf("got page %d/%d, want 1/3", first.Number(), first.Count())
	}
	// Range reports the rows actually present, not the page size: a page
	// with three rows is "1-3 of 20", not "1-8 of 20".
	if first.Range() != "1-3 of 20" {
		t.Errorf("Range() = %q, want %q", first.Range(), "1-3 of 20")
	}

	last := NewPage([]int{1, 2}, 18, 16, 8)
	if !last.HasPrev() {
		t.Error("last page must have a previous")
	}
	if last.HasNext() {
		t.Error("last page must not have a next")
	}
	if last.Range() != "17-18 of 18" {
		t.Errorf("Range() = %q, want %q", last.Range(), "17-18 of 18")
	}
	if last.NextOffset() != 16 {
		t.Errorf("NextOffset() on the last page should stay put, got %d", last.NextOffset())
	}
}

// A short final page must not claim to run past the end, which would render a
// misleading "17-24 of 20".
func TestPageRangeClampsToTotal(t *testing.T) {
	p := NewPage([]int{1, 2}, 20, 16, 8)
	if got := p.Range(); got != "17-18 of 20" {
		t.Fatalf("Range() = %q, want %q", got, "17-18 of 20")
	}
}

func TestPageWithZeroLimitCannotDivideByZero(t *testing.T) {
	// NewPage normalises, so this should never reach an unnormalised state --
	// but the navigation helpers are exported and must not panic if one does.
	p := Page[int]{Items: []int{1}, Total: 5, Offset: 0, Limit: 0}
	if got := p.Number(); got != 1 {
		t.Errorf("Number() with zero limit = %d, want 1", got)
	}
	if got := p.Count(); got != 1 {
		t.Errorf("Count() with zero limit = %d, want 1", got)
	}
}

func TestParsePaging(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantPage   int
		wantOffset int
	}{
		{"no argument is page one", nil, 1, 0},
		{"page two", []string{"2"}, 2, 8},
		{"page five", []string{"5"}, 5, 32},
		{"zero clamps to page one", []string{"0"}, 1, 0},
		{"negative clamps to page one", []string{"-3"}, 1, 0},
		{"garbage clamps to page one", []string{"abc"}, 1, 0},
		{"surrounding space tolerated", []string{"  3 "}, 3, 16},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParsePaging(tc.args)
			if got.Page != tc.wantPage || got.Offset != tc.wantOffset {
				t.Fatalf("ParsePaging(%v) = page %d offset %d, want page %d offset %d",
					tc.args, got.Page, got.Offset, tc.wantPage, tc.wantOffset)
			}
		})
	}
}

// The operator typing a page number far beyond the end should land somewhere
// sane rather than erroring or showing a blank page forever.
func TestParsePagingBeyondEndIsClampedByQuery(t *testing.T) {
	got := ParsePaging([]string{"999999"})
	if got.Offset != (999999-1)*DefaultPageSize {
		t.Fatalf("unexpected offset %d", got.Offset)
	}
	// FindCompanies returns an empty page here, and the handler reports that
	// rather than crashing -- covered by the Page.Empty() guard in handlers.
}

func TestShortIDMatchesMigration008(t *testing.T) {
	// Migration 008 defines short_id as left(replace(id::text,'-',''), 12).
	// ShortID must produce the identical string or every callback resolves to
	// nothing.
	const id = "3bcdf105-0a22-4f6b-9c31-2b7e5a1d4e88"
	if got := ShortID(id); got != "3bcdf1050a22" {
		t.Fatalf("ShortID(%q) = %q, want %q", id, got, "3bcdf1050a22")
	}
	if got := ShortID("  3BCDF105-0A22-4F6B-9C31-2B7E5A1D4E88 "); got != "3bcdf1050a22" {
		t.Fatalf("ShortID should normalise case and padding, got %q", got)
	}
}

func TestNormalizeShortID(t *testing.T) {
	tests := []struct{ in, want string }{
		{"3BCDF1050A22", "3bcdf1050a22"},
		{"3bcdf105-0a22-4f6b-9c31-2b7e5a1d4e88", "3bcdf1050a224f6b9c312b7e5a1d4e88"},
		{" 3bcdf105 0a22 ", "3bcdf1050a22"},
		{"0x3bcdf1050a22", "3bcdf1050a22"},
		{"", ""},
	}
	for _, tc := range tests {
		if got := NormalizeShortID(tc.in); got != tc.want {
			t.Errorf("NormalizeShortID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateShortID(t *testing.T) {
	if err := ValidateShortID("3bcdf1050a22"); err != nil {
		t.Errorf("a valid short id was rejected: %v", err)
	}
	if err := ValidateShortID(""); err == nil {
		t.Error("empty id should be rejected")
	}
	if err := ValidateShortID("3bcdf105"); err == nil {
		t.Error("too-short id should be rejected")
	}
	if err := ValidateShortID("3bcdf1050a2z"); err == nil {
		t.Error("non-hex id should be rejected")
	}
	// A full uuid normalises to 32 hex characters, which is not a short id.
	if err := ValidateShortID("3bcdf105-0a22-4f6b-9c31-2b7e5a1d4e88"); err == nil {
		t.Error("a full uuid should not be accepted as a short id")
	}
}

// Telegram caps callback_data at 64 bytes. "p:" plus a short id is 14, leaving
// room for a second field; this guards against a future widening of ShortID.
func TestShortIDFitsCallbackDataBudget(t *testing.T) {
	const callbackBudget = 64
	payload := "p:" + ShortID("3bcdf105-0a22-4f6b-9c31-2b7e5a1d4e88")
	if len(payload) > callbackBudget {
		t.Fatalf("callback data %q is %d bytes, over Telegram's %d", payload, len(payload), callbackBudget)
	}
}

func TestEscapeLikeNeutralisesWildcards(t *testing.T) {
	// Without escaping, a search for "100%" matches every price.
	got := escapeLike("100%")
	if got != `100\%` {
		t.Fatalf("escapeLike(\"100%%\") = %q, want %q", got, `100\%`)
	}
	got = escapeLike("a_b")
	if got != `a\_b` {
		t.Fatalf("escapeLike(\"a_b\") = %q, want %q", got, `a\_b`)
	}
	// A backslash must be escaped first or it would escape the next wildcard.
	got = escapeLike(`a\%b`)
	if got != `a\\\%b` {
		t.Fatalf("escapeLike(%q) = %q", `a\%b`, got)
	}
}
