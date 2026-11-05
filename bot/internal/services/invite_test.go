package services

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAppendInviteNoLinkLeavesBodyAlone(t *testing.T) {
	body := "Paracetamol 500mg — 12.50 ETB"
	if got := AppendInvite(body, ""); got != body {
		t.Fatalf("AppendInvite with no link changed the body: %q", got)
	}
}

func TestAppendInviteAddsLinkAndKeepsBudget(t *testing.T) {
	link := SelfLinkURL("adulispbot")("+251911000001")
	if link == "" {
		t.Fatal("SelfLinkURL returned an empty link")
	}
	if !strings.Contains(link, "?start=b_") {
		t.Fatalf("link does not carry a self-link payload: %q", link)
	}

	body := strings.Repeat("a", MaxSMSBytes+200)
	got := AppendInvite(body, link)
	if len(got) > MaxSMSBytes {
		t.Fatalf("message is %d bytes, over the %d limit", len(got), MaxSMSBytes)
	}
	if !strings.HasSuffix(got, link) {
		t.Fatalf("link is not the tail of the message: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncation produced invalid UTF-8")
	}
}

func TestAppendInviteDoesNotSplitMultibyteBody(t *testing.T) {
	link := SelfLinkURL("adulispbot")("+251911000001")
	body := strings.Repeat("é", 2000)
	got := AppendInvite(body, link)
	if !utf8.ValidString(got) {
		t.Fatal("truncation split a multi-byte character")
	}
	if len(got) > MaxSMSBytes {
		t.Fatalf("message is %d bytes, over the %d limit", len(got), MaxSMSBytes)
	}
}

func TestSelfLinkURLRejectsEmptyUsername(t *testing.T) {
	if fn := SelfLinkURL(""); fn != nil {
		t.Fatal("an empty username must disable invites, not build a URL")
	}
	if fn := SelfLinkURL("   "); fn != nil {
		t.Fatal("a blank username must disable invites")
	}
}

func TestSelfLinkURLPayloadRoundTrips(t *testing.T) {
	fn := SelfLinkURL("@adulispbot")
	if fn == nil {
		t.Fatal("a username must build a link")
	}
	link := fn("+251911000001")
	const marker = "?start="
	i := strings.Index(link, marker)
	if i < 0 {
		t.Fatalf("link has no start payload: %q", link)
	}
	phone, ok := ParseSelfLink(link[i+len(marker):])
	if !ok || phone != "+251911000001" {
		t.Fatalf("payload round trip = %q, %v", phone, ok)
	}
}
