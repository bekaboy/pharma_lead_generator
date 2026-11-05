package handlers

import (
	"testing"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
)

func TestNormalizeProductCreateType(t *testing.T) {
	cases := map[string]string{
		"":          services.ProductTypeGeneral,
		"skip":      services.ProductTypeGeneral,
		" general ": services.ProductTypeGeneral,
		"Medicine":  services.ProductTypeMedicine,
		"equipment": services.ProductTypeEquipment,
	}
	for input, want := range cases {
		if got := normalizeProductCreateType(input); got != want {
			t.Errorf("normalizeProductCreateType(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestProductQuestionKeyboardCancelsToProducts(t *testing.T) {
	state := &services.FSMState{
		State: fsm.StateProductCreate,
		Data:  map[string]string{"org_short": "abc123def456"},
		Step:  0,
	}
	markup := productQuestionKeyboard(state)
	want := "prodcancel:abc123def456"
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if button.Data == want {
				return
			}
		}
	}
	t.Fatalf("product question keyboard has no %q button", want)
}
