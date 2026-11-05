package services

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateToMaxBytesKeepsValidUTF8(t *testing.T) {
	// Amharic is two bytes per character, so a 2048-byte cut lands mid-character
	// about half the time. A plain s[:limit] would then emit invalid UTF-8 that
	// renders as replacement characters on the handset.
	amharic := strings.Repeat("፡", 2000) // each rune is 3 bytes
	for limit := 1; limit <= 16; limit++ {
		got := TruncateToMaxBytes(amharic, limit)
		if len(got) > limit {
			t.Errorf("limit %d: got %d bytes", limit, len(got))
		}
		if !utf8.ValidString(got) {
			t.Errorf("limit %d: result is not valid UTF-8", limit)
		}
	}
}

func TestTruncateToMaxBytesLeavesShortInputAlone(t *testing.T) {
	if got := TruncateToMaxBytes("hello", 2048); got != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestTruncateToMaxBytesKeepsAsMuchAsFits(t *testing.T) {
	// 4-byte runes: a limit of 10 must keep two whole characters, not one and a
	// half.
	emoji := strings.Repeat("🎉", 10) // 4 bytes each
	got := TruncateToMaxBytes(emoji, 10)
	if len(got) != 8 {
		t.Errorf("got %d bytes, want 8 (two whole runes)", len(got))
	}
	if got != "🎉🎉" {
		t.Errorf("got %q, want two whole runes", got)
	}
}

func TestTruncateToMaxBytesZeroLimit(t *testing.T) {
	if got := TruncateToMaxBytes("hello", 0); got != "hello" {
		t.Errorf("a non-positive limit should leave the text alone, got %q", got)
	}
}

func TestMaxSMSBytesMatchesAPI(t *testing.T) {
	// The API validates content with govalidator's "max" rule, which is
	// reflect.Value.Len() -- a byte count. Counting runes here would let a
	// message through that the API then rejects.
	if MaxSMSBytes != 2048 {
		t.Fatalf("MaxSMSBytes = %d, want 2048", MaxSMSBytes)
	}
}
