package services

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The catalogue's pharmaceutical detail was write-only for the lifetime of the
// admin screens.
//
// CreateProduct and the importer write brand, generic name, strength, dosage
// form, manufacturer, pack size and rx_required, but the admin list and the
// single-product read stopped at notes, so no screen or review summary could
// ever show them. A product was stored and read back blank.
//
// A column list inside a SQL string is invisible to a compiler, so this asserts
// every SELECT that reads the medicines table for the catalogue includes them.
func TestCatalogueReadersIncludePharmaceuticalColumns(t *testing.T) {
	required := []string{
		"brand", "generic_name", "strength", "dosage_form",
		"manufacturer", "pack_size", "rx_required",
	}

	for _, list := range []string{adminMedicineColumns} {
		for _, col := range required {
			if !strings.Contains(list, col) {
				t.Errorf("the catalogue projection is missing %q, so the column is never read:\n%s",
					col, list)
			}
		}
	}
}

// The projection and the scan destinations must stay in step: a column added to
// one and not the other is a runtime "number of destinations does not match
// number of parameters" error, and a column scanned but not selected is the
// exact bug above in reverse.
func TestProjectionAndScanAgree(t *testing.T) {
	cols := 0
	for _, line := range strings.Split(adminMedicineColumns, ",") {
		if strings.TrimSpace(line) != "" {
			cols++
		}
	}

	m := &Medicine{}
	dest := medicineScanDest(m)
	if len(dest) != cols {
		t.Errorf("the projection selects %d columns but the scan takes %d destinations", cols, len(dest))
	}
}

// The channel post template renders {{Brand}}, {{GenericName}} and {{Strength}},
// so the grouped offer projection must carry them. It is assembled with a
// format string, which the literal scan below deliberately skips, so the
// columns are asserted here instead.
func TestGroupedOfferProjectionKeepsChannelDetail(t *testing.T) {
	for _, col := range []string{"brand", "generic_name", "strength"} {
		if !strings.Contains(groupedOfferColumns, col) {
			t.Errorf("groupedOfferColumns is missing %q; "+
				"a channel post would render an empty placeholder", col)
		}
	}
}

// Any other SELECT over the medicines table must be reviewed deliberately: it is
// either a different shape on purpose, or the same omission again.
func TestNoCatalogueSelectDropsPharmaceuticalColumns(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool {
		return strings.HasSuffix(fi.Name(), ".go") && !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// Files whose reads over the medicines table are deliberately a different
	// shape, each with its reason. An unexplained exception is how the original
	// bug stays hidden, so every one has to justify itself.
	allowed := map[string]string{
		"products.go": "the company-facing submission and review flow reads its own " +
			"projection, which already includes the pharmaceutical columns",
		"product_query.go":   "paging and search return ids and counts, not full rows",
		"catalogue_query.go": "aggregates only",
		"channel_media.go": "projects a single image object key for a channel post; " +
			"a post needs the picture, not the catalogue detail",
		"product_crud.go": "reads an id only, to test whether a product already exists " +
			"under a normalised name",
		"promotions.go": "the transition selects id and name only; it notifies about " +
			"a request and never renders catalogue detail",
	}

	// Every allowlist entry must be justified, so a stale one is visible.
	used := map[string]bool{}
	for _, pkg := range pkgs {
		for path, file := range pkg.Files {
			name := filepath.Base(path)
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				sql := lit.Value
				if !strings.Contains(sql, "FROM medicines") && !strings.Contains(sql, "from medicines") {
					return true
				}
				if !strings.Contains(sql, "SELECT") {
					return true
				}
				// An aggregate needs no column list, but the file has still been
				// reviewed, so it counts as used.
				if strings.Contains(sql, "count(") || strings.Contains(sql, "COUNT(") {
					used[name] = true
					return true
				}
				// The catalogue projection is assembled from a constant, so it
				// is covered by the projection test above.
				if strings.Contains(sql, "+adminMedicineColumns+") || strings.Contains(sql, "medicineColumns+") {
					return true
				}
				for _, col := range []string{"brand", "generic_name", "strength"} {
					if !strings.Contains(sql, col) {
						if _, ok := allowed[name]; ok {
							used[name] = true
							return true
						}
						t.Errorf("%s reads the medicines table without %q; "+
							"if that is deliberate, add it to the allowlist with a reason",
							name, col)
					}
				}
				return true
			})
		}
	}
	for name := range allowed {
		if !used[name] {
			t.Errorf("allowlist entry %q is stale: nothing in that file reads the "+
				"medicines table in the shape this check looks for", name)
		}
	}
}
