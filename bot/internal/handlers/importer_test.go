package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestPromotionMarksDistinguishReviewStates(t *testing.T) {
	marks := map[string]string{
		services.PromotionDraft:     "📝",
		services.PromotionSubmitted: "📨",
		services.PromotionApproved:  "✅",
		services.PromotionRejected:  "❌",
	}
	for status, want := range marks {
		if got := promotionMark(status); got != want {
			t.Errorf("%s: mark = %q, want %q", status, got, want)
		}
	}
	if got := promotionStatusLabel(services.PromotionSubmitted); got != "needs your approval" {
		t.Errorf("submitted label = %q", got)
	}
}

// Telegram rejects callback data over 64 bytes. Every importer edit payload is
// an 8-character short id plus a field key, so pin the longest.
func TestImporterEditPayloadsFitTelegram(t *testing.T) {
	const short = "AbCdEfGh"
	for _, f := range productEditFields {
		data := "own:edit:" + short + ":" + f.key
		if len(data) > 64 {
			t.Errorf("%q is %d bytes, over Telegram's 64-byte callback limit", data, len(data))
		}
		if strings.Count(data, ":") != 3 {
			t.Errorf("%q must parse as own:edit:<short>:<field>", data)
		}
	}
}
