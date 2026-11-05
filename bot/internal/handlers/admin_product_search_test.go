package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestProductSearchLineIncludesCompanyContactAndPrice(t *testing.T) {
	p := services.ProductSearchResult{MedicineListItem: services.MedicineListItem{
		ID:              "abcdef012345",
		Name:            "Paracetamol 500mg",
		CompanyName:     "Adulis Pharma",
		CompanyLocation: "Bole",
		CompanyPhone:    "+251911234567",
		Price:           12.5,
		StockQty:        300,
	}}
	line := productSearchLine(p, "Paracetamol")
	for _, want := range []string{
		"Paracetamol 500mg", "Adulis Pharma", "Bole", "+251911234567",
		"12.50 ETB", "300 in stock", "abcdef012345",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("search line is missing %q:\n%s", want, line)
		}
	}
}

func TestProductSearchMarkupHasProductOrgAndPagingButtons(t *testing.T) {
	page := services.NewPage([]services.ProductSearchResult{{
		MedicineListItem: services.MedicineListItem{
			ID:          "abcdef012345",
			CompanyID:   "fedcba543210",
			Name:        "Paracetamol 500mg",
			CompanyName: "Adulis Pharma",
		},
	}}, 20, 8, 8)

	markup := productSearchMarkup(page, true)
	want := map[string]bool{
		"prde:abcdef012345:raw": false,
		"org:fedcba543210:view": false,
		"ps:0":                  false,
		"ps:16":                 false,
		dashProductSearch:       false,
		dashHome:                false,
	}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if _, ok := want[button.Data]; ok {
				want[button.Data] = true
			}
		}
	}
	for data, present := range want {
		if !present {
			t.Errorf("search results are missing a button for %q", data)
		}
	}
}

func TestProductSearchMarkupOmitsPagingForCommandSearch(t *testing.T) {
	page := services.NewPage([]services.ProductSearchResult{{
		MedicineListItem: services.MedicineListItem{
			ID:          "abcdef012345",
			CompanyID:   "fedcba543210",
			Name:        "Paracetamol 500mg",
			CompanyName: "Adulis Pharma",
		},
	}}, 20, 0, 8)

	markup := productSearchMarkup(page, false)
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if strings.HasPrefix(button.Data, "ps:") {
				t.Errorf("command search has paging button %q without FSM state", button.Data)
			}
		}
	}
}

func TestProductSearchLineShowsRawSnippetOnlyForRawMatch(t *testing.T) {
	p := services.ProductSearchResult{
		MedicineListItem: services.MedicineListItem{
			ID: "abcdef012345", Name: "Amyn 250 Capsule", CompanyName: "Adulis Pharma",
		},
		RawText: "5. Amyn 250 Capsule\nManufacturer: Cadila\nPrice: 370",
	}
	line := productSearchLine(p, "Cadila")
	if !strings.Contains(line, "Manufacturer: Cadila") {
		t.Errorf("raw match snippet missing:\n%s", line)
	}
	line = productSearchLine(p, "Amyn")
	if strings.Contains(line, "Manufacturer: Cadila") {
		t.Errorf("structured match should not show a raw snippet:\n%s", line)
	}
}

func TestSnippetAroundTruncatesAndKeepsTheMatch(t *testing.T) {
	raw := strings.Repeat("x", 300) + " NEEDLE " + strings.Repeat("y", 300)
	got := snippetAround(raw, "NEEDLE", 80)
	if len([]rune(got)) > 82 {
		t.Errorf("snippet is %d runes, want at most 82: %q", len([]rune(got)), got)
	}
	if !strings.Contains(got, "NEEDLE") {
		t.Errorf("snippet lost the match: %q", got)
	}
}
