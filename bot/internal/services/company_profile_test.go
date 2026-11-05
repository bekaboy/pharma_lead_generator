package services

import (
	"strings"
	"testing"
)

// ResolveCompany must accept all three identifier forms the operator has to
// hand: the 12-character short id carried by inline buttons, a full uuid pasted
// from an admin view, and an invite code from an older message. There is no
// reason to make the operator remember which is which.
func TestNormalizeShortIDDoesNotTruncateAFullUUID(t *testing.T) {
	const uuid = "3bcdf105-0a22-4f6b-9c31-2b7e5a1d4e88"

	// A full uuid normalises to all 32 hex characters rather than the first 12,
	// because ResolveCompany falls back to a full-uuid lookup on the untruncated
	// value when the short-id lookup misses.
	if got := NormalizeShortID(uuid); got != "3bcdf1050a224f6b9c312b7e5a1d4e88" {
		t.Errorf("NormalizeShortID(uuid) = %q, want all 32 hex characters", got)
	}
	if got := ShortID(uuid); got != "3bcdf1050a22" {
		t.Errorf("ShortID(uuid) = %q, want %q", got, "3bcdf1050a22")
	}
}

func TestNormalizeShortIDAcceptsOperatorInput(t *testing.T) {
	for _, in := range []string{"3bcdf1050a22", " 3bcdf1050a22 ", "3BCDF1050A22", "3bcdf105-0a22"} {
		if got := NormalizeShortID(in); got != "3bcdf1050a22" {
			t.Errorf("NormalizeShortID(%q) = %q, want %q", in, got, "3bcdf1050a22")
		}
	}
}

func TestGenerateInviteCode(t *testing.T) {
	code, err := GenerateInviteCode(8)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 8 {
		t.Fatalf("got %q, want 8 characters", code)
	}
	for _, r := range code {
		if !strings.ContainsRune(inviteAlphabet, r) {
			t.Errorf("invite code contains %q which is not in the alphabet", r)
		}
	}

	other, _ := GenerateInviteCode(8)
	if code == other {
		t.Error("two consecutive invite codes were identical")
	}
}

// A code is read aloud or copied from a screenshot, so the alphabet must never
// contain both halves of a confusable pair. Excluding one side of each pair is
// enough -- "L" is fine as long as neither "1" nor "I" is also present.
func TestInviteAlphabetAvoidsConfusablePairs(t *testing.T) {
	pairs := [][2]rune{
		{'0', 'O'},
		{'1', 'I'}, {'1', 'L'}, {'I', 'L'},
		{'5', 'S'},
		{'8', 'B'},
		{'2', 'Z'},
	}
	for _, pair := range pairs {
		first := strings.ContainsRune(inviteAlphabet, pair[0])
		second := strings.ContainsRune(inviteAlphabet, pair[1])
		if first && second {
			t.Errorf("alphabet contains both %q and %q, which are easily confused", pair[0], pair[1])
		}
	}
}

func TestInviteAlphabetHasNoVowels(t *testing.T) {
	for _, v := range []rune{'A', 'E', 'I', 'O', 'U'} {
		if strings.ContainsRune(inviteAlphabet, v) {
			t.Errorf("alphabet contains vowel %q, so a code could spell a word", v)
		}
	}
}

func TestEditableCompanyFieldsIsSorted(t *testing.T) {
	fields := EditableCompanyFields()
	if len(fields) == 0 {
		t.Fatal("expected some editable fields")
	}
	for i := 1; i < len(fields); i++ {
		if fields[i-1] > fields[i] {
			t.Fatalf("fields are not sorted: %q before %q", fields[i-1], fields[i])
		}
	}
	// The columns the admin cannot set directly must not appear, or an operator
	// could reach deleted_at or the media ids by typo.
	for _, forbidden := range []string{"id", "status", "deleted_at", "license_media_id", "logo_media_id"} {
		for _, f := range fields {
			if f == forbidden {
				t.Errorf("%q must not be directly editable", forbidden)
			}
		}
	}
}
