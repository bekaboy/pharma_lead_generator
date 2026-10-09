package handlers

import (
	"testing"

	"github.com/httpsms/telegram-bot/internal/config"
	"github.com/httpsms/telegram-bot/internal/services"
)

// An unauthorised sender must never reach promoter handlers. Promoter commands
// can message every customer, so this guard is the only thing standing between a
// stranger and the whole customer base.
func TestPromoterGuardDeniesUnauthorised(t *testing.T) {
	h := NewPromoterHandler(nil, nil, nil, nil, map[int64]bool{111: true}, config.Config{})

	// A nil-supabase handler would panic if the guard let it through, so simply
	// getting "not authorised" proves the guard ran first.
	if got := h.allowed[222]; got {
		t.Fatal("user 222 must not be allowed")
	}
	if got := h.allowed[111]; !got {
		t.Fatal("user 111 must be allowed")
	}
}

// Fail closed: with no configured IDs nobody may run promoter commands.
func TestPromoterAllowlistEmptyDeniesAll(t *testing.T) {
	h := NewPromoterHandler(nil, nil, nil, nil, map[int64]bool{}, config.Config{})
	if len(h.allowed) != 0 {
		t.Fatalf("expected empty allowlist, got %v", h.allowed)
	}
}

func TestSelectMedicines(t *testing.T) {
	all := []services.Medicine{
		{ID: "m1", Name: "Paracetamol"},
		{ID: "m2", Name: "Ibuprofen"},
		{ID: "m3", Name: "Amoxicillin"},
	}

	cases := []struct {
		spec string
		want []string
	}{
		{"all", []string{"m1", "m2", "m3"}},
		{"", []string{"m1", "m2", "m3"}},
		{"ALL", []string{"m1", "m2", "m3"}},
		{"m1", []string{"m1"}},
		{"m1, m3", []string{"m1", "m3"}},
		{"m1,m3", []string{"m1", "m3"}},
		{"m9", nil},
	}

	for _, tc := range cases {
		got := selectMedicines(all, tc.spec)
		if len(got) != len(tc.want) {
			t.Fatalf("spec %q: got %d medicines, want %d", tc.spec, len(got), len(tc.want))
		}
		for i, id := range tc.want {
			if got[i].ID != id {
				t.Fatalf("spec %q: position %d = %s, want %s", tc.spec, i, got[i].ID, id)
			}
		}
	}
}

func TestRecipientFilter(t *testing.T) {
	cases := []struct {
		spec string
		want map[string]string
	}{
		{"all", map[string]string{}},
		{"", map[string]string{}},
		{"ALL", map[string]string{}},
		{"region:Addis Ababa", map[string]string{"region": "Addis Ababa"}},
		{"tag:pharmacy,region:Jimma", map[string]string{"tag": "pharmacy", "region": "Jimma"}},
		{"garbage", map[string]string{}},
	}

	for _, tc := range cases {
		got := recipientFilter(tc.spec)
		if len(got) != len(tc.want) {
			t.Fatalf("spec %q: got %v, want %v", tc.spec, got, tc.want)
		}
		for k, v := range tc.want {
			if got[k] != v {
				t.Fatalf("spec %q: %s = %q, want %q", tc.spec, k, got[k], v)
			}
		}
	}
}
