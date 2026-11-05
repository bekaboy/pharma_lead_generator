package handlers

import (
	"fmt"
	"github.com/httpsms/telegram-bot/internal/services"
	"testing"
)

// Telegram rejects a button whose callback_data exceeds 64 bytes. The catalogue
// carries its whole view state inline, so the worst case (deep offset, filter
// chip, full-length org short id) has to fit.
func TestProductCallbackFitsTelegramBudget(t *testing.T) {
	const budget = 64
	worst := encodeProductList("abcdef012345", "noimg", 999999)
	if len(worst) > budget {
		t.Fatalf("worst-case callback %q is %d bytes, over %d", worst, len(worst), budget)
	}
	t.Logf("worst case %q = %d bytes (budget %d)", worst, len(worst), budget)

	// Also check the per-product payloads and the chip row, which is the real
	// constraint: every chip must fit individually.
	for _, f := range productFilters() {
		payload := encodeProductList("abcdef012345", f.code, 999999)
		if len(payload) > budget {
			t.Errorf("filter %q payload is %d bytes", f.code, len(payload))
		}
	}
	if got := fmt.Sprintf("%s:%s:img", cbProductItem, "abcdef012345"); len(got) > budget {
		t.Errorf("product item payload is %d bytes", len(got))
	}
}

func TestProductListCallbackRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		org, filter string
		offset      int
	}{
		{"abcdef012345", "all", 0},
		{"abcdef012345", "noimg", 24576},
		{cbAllOrgs, "exp", 8},
	} {
		payload := encodeProductList(tc.org, tc.filter, tc.offset)
		spec, ok := decodeProductList(payload)
		if !ok {
			t.Fatalf("could not decode %q", payload)
		}
		wantOrg := tc.org
		if wantOrg == cbAllOrgs {
			wantOrg = ""
		}
		if spec.orgShort != wantOrg {
			t.Errorf("org: got %q, want %q", spec.orgShort, wantOrg)
		}
		if spec.filter.code != tc.filter {
			t.Errorf("filter: got %q, want %q", spec.filter.code, tc.filter)
		}
		if spec.offset != tc.offset {
			t.Errorf("offset: got %d, want %d", spec.offset, tc.offset)
		}
	}
}

func TestDecodeProductListRejectsMalformed(t *testing.T) {
	for _, bad := range []string{
		"prod:abc:all",            // too few fields
		"prod:abc:all:1:2",        // too many
		"prod:abc:notafilter:0",   // unknown filter
		"prod:abc:all:notanumber", // non-numeric offset
		"prod:abc:all:-5",         // negative offset
		"prd:abcdef012345:edit",   // wrong prefix
		"",                        // empty
	} {
		if _, ok := decodeProductList(bad); ok {
			t.Errorf("decodeProductList(%q) should have failed", bad)
		}
	}
}

func TestProductFiltersApplyDistinctPredicates(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range productFilters() {
		if seen[f.code] {
			t.Errorf("duplicate filter code %q", f.code)
		}
		seen[f.code] = true
	}

	// Each chip must actually set something, or a chip that silently does
	// nothing is worse than no chip.
	var all, inStock, noImg, exp services.ProductQuery
	for _, f := range productFilters() {
		switch f.code {
		case "all":
			f.apply(&all)
		case "stock":
			f.apply(&inStock)
		case "noimg":
			f.apply(&noImg)
		case "exp":
			f.apply(&exp)
		}
	}
	if inStock.InStockOnly != true {
		t.Error("the in-stock chip does not set InStockOnly")
	}
	if noImg.MissingImageOnly != true {
		t.Error("the no-photo chip does not set MissingImageOnly")
	}
	if exp.ExpiringBefore == nil {
		t.Error("the expiring chip does not set a cutoff")
	}
	if all.InStockOnly || all.MissingImageOnly || all.ExpiringBefore != nil {
		t.Error("the all chip applies a filter")
	}
}
