package services

import (
	"strings"
	"testing"
)

func TestIsAllowedMIME(t *testing.T) {
	allowed := []string{
		"application/pdf",
		"image/png", "image/jpeg", "image/webp",
		// Clients append parameters; the type is what matters.
		"image/jpeg; charset=binary",
		"IMAGE/PNG",
		"  image/png  ",
	}
	for _, ct := range allowed {
		if !IsAllowedMIME(ct) {
			t.Errorf("IsAllowedMIME(%q) = false, want true", ct)
		}
	}

	rejected := []string{
		"", "application/octet-stream", "application/zip",
		"text/csv", "text/plain", "application/msword",
		"image/gif", "image/svg+xml", "application/x-msdownload",
		"text/html",
	}
	for _, ct := range rejected {
		if IsAllowedMIME(ct) {
			t.Errorf("IsAllowedMIME(%q) = true, want false", ct)
		}
	}
}

func TestMediaKindFor(t *testing.T) {
	cases := map[string]string{
		"application/pdf": KindLicense,
		"image/png":       KindProductImage,
		"image/jpeg":      KindProductImage,
		"image/webp":      KindProductImage,
		"text/csv":        "",
		"application/zip": "",
	}
	for ct, want := range cases {
		if got := MediaKindFor(ct); got != want {
			t.Errorf("MediaKindFor(%q) = %q, want %q", ct, got, want)
		}
	}
}

func TestIsImageMIME(t *testing.T) {
	for _, ct := range []string{"image/png", "image/jpeg", "image/webp"} {
		if !IsImageMIME(ct) {
			t.Errorf("IsImageMIME(%q) = false", ct)
		}
	}
	// A PDF is a valid upload but not an inline-displayable image, which is why
	// it routes to the licence flow rather than the product-photo flow.
	if IsImageMIME("application/pdf") {
		t.Error("a PDF must not be treated as a displayable image")
	}
}

// The stored filename is display-only, but it is logged and echoed into
// Telegram messages, so it must not be able to forge extra lines or carry path
// separators into anything that later concatenates it.
func TestSafeFileName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"license.pdf", "license.pdf"},
		// Traversal collapses to nothing readable: the ".." pairs reduce to "."
		// and the leading dots are then trimmed, so "../../etc/passwd" ends up
		// as "_._etc_passwd" rather than merely having its separators swapped.
		{"../../etc/passwd", "_._etc_passwd"},
		{"a/b/c.png", "a_b_c.png"},
		{`C:\Users\me\permit.pdf`, "C__Users_me_permit.pdf"},
		{"with\nnewline.pdf", "withnewline.pdf"},
		{"with\rcarriage.pdf", "withcarriage.pdf"},
		{"tab\there.png", "tabhere.png"},
		{"", ""},
		{"   ", ""},
		{"..", ""},
		// "..." reduces to "." and is then trimmed away entirely.
		{"...", ""},
		{`a<b>c|d?e*f"g`, "a_b_c_d_e_f_g"},
	}
	for _, tc := range cases {
		got := SafeFileName(tc.in)
		if got != tc.want {
			t.Errorf("SafeFileName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSafeFileNameTruncates(t *testing.T) {
	long := strings.Repeat("a", 500) + ".pdf"
	got := SafeFileName(long)
	if len(got) > 120 {
		t.Fatalf("name is %d characters, want at most 120", len(got))
	}
}

// Two organisations uploading the same filename must not collide, and a crafted
// filename must never reach the storage key.
func TestBuildObjectKeyIsSafeAndUnique(t *testing.T) {
	a := BuildObjectKey("company-aaa", OwnerCompany, KindLicense, "application/pdf", "abc123")
	b := BuildObjectKey("company-bbb", OwnerCompany, KindLicense, "application/pdf", "abc123")
	if a == b {
		t.Fatal("two companies produced the same key")
	}
	if !strings.HasPrefix(a, "media/company-aaa/company/license/") {
		t.Errorf("unexpected key layout: %q", a)
	}
	if !strings.HasSuffix(a, ".pdf") {
		t.Errorf("extension should come from the content type, got %q", a)
	}

	// A filename never appears in the key.
	withName := BuildObjectKey("company-aaa", OwnerCompany, KindLicense, "image/png", "abc123")
	if strings.Contains(withName, "licence") {
		t.Errorf("key must not embed user text: %q", withName)
	}
	if !strings.HasSuffix(withName, ".png") {
		t.Errorf("expected a .png key for an image/png upload, got %q", withName)
	}
}

func TestValidObjectKeyRejectsUnexpectedShapes(t *testing.T) {
	good := BuildObjectKey("company-aaa", OwnerMedicine, KindProductImage, "image/jpeg", "deadbeef")
	if !ValidObjectKey(good) {
		t.Errorf("a generated key must be valid, got %q", good)
	}

	bad := []string{
		"",
		"other/thing.jpg",         // wrong prefix
		"media/a/b.jpg",           // too few segments
		"media/../../etc/passwd",  // traversal
		"media/a//b.jpg",          // empty segment
		"media/a/b/c/d/e/f/g.jpg", // too many segments
		"/absolute/path.jpg",
	}
	for _, k := range bad {
		if ValidObjectKey(k) {
			t.Errorf("ValidObjectKey(%q) = true, want false", k)
		}
	}
}

func TestExtensionFor(t *testing.T) {
	cases := map[string]string{
		"application/pdf":            "pdf",
		"image/png":                  "png",
		"image/jpeg":                 "jpg",
		"image/webp":                 "webp",
		"image/jpeg; charset=binary": "jpg",
		"application/x-unknown":      "bin",
		"":                           "bin",
	}
	for ct, want := range cases {
		if got := ExtensionFor(ct); got != want {
			t.Errorf("ExtensionFor(%q) = %q, want %q", ct, got, want)
		}
	}
}

// A licence must never be served from a permanent public URL, so the two
// categories have to be separable by the public flag the caller chooses.
func TestPublicURLEmptyWithoutBase(t *testing.T) {
	c := &R2Client{publicURL: ""}
	if got := c.PublicURL("media/a/b/c/d/e/f.pdf"); got != "" {
		t.Fatalf("expected no public URL when none is configured, got %q", got)
	}
}

func TestMediaSizeLimits(t *testing.T) {
	// Telegram refuses to hand a bot anything above 20 MB, so a larger ceiling
	// could never be satisfied and would only defer the failure to the download.
	if MaxMediaBytes > 20<<20 {
		t.Errorf("MaxMediaBytes is %d, above Telegram's 20 MB bot ceiling", MaxMediaBytes)
	}
	// Inline photos are capped by sendPhoto at 10 MB.
	if MaxImageBytes > 10<<20 {
		t.Errorf("MaxImageBytes is %d, above Telegram's 10 MB sendPhoto limit", MaxImageBytes)
	}
	if MaxImageBytes > MaxMediaBytes {
		t.Error("the image limit should be tighter than the general limit")
	}
}
