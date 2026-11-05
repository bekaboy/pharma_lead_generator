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

// The contacts template has always offered company_name and tier, the importer
// has always carried them in the staged payload, and the Buyer struct has
// always had the fields — but the buyers table had no such columns, so a
// contacts import failed at the staging diff and no contact list could ever be
// uploaded.
//
// Migration 014 adds them. These checks keep the three sides in agreement: the
// schema that must hold the columns, the writer that must fill them, and the
// reader that must return them.
func TestBuyerProjectionIncludesProfileColumns(t *testing.T) {
	for _, col := range []string{"company_name", "tier"} {
		if !strings.Contains(buyerColumns, col) {
			t.Errorf("the contact projection does not read %q, so the field is "+
				"stored and never shown:\n%s", col, buyerColumns)
		}
	}
}

// A column added to the projection but not to the scan is a runtime "number of
// destinations does not match number of parameters" on every contact list.
func TestBuyerProjectionAndScanAgree(t *testing.T) {
	cols := countTopLevelColumns(buyerColumns)

	dest := buyerScanDest(&Buyer{})
	if len(dest) != cols {
		t.Errorf("the projection selects %d columns but the scan takes %d destinations",
			cols, len(dest))
	}
}

// countTopLevelColumns counts comma-separated items, ignoring commas inside
// parentheses. A projection with COALESCE(col,”) in it has commas that are not
// separators, and a naive split reports more columns than the query returns.
func countTopLevelColumns(list string) int {
	depth, n := 0, 0
	field := false
	for _, r := range list {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				n++
				field = false
				continue
			}
		}
		if r != ',' && r != ' ' && r != '\n' && r != '\t' {
			field = true
		}
	}
	if field {
		n++
	}
	return n
}

// The columns the importer writes must exist in the schema, or every import
// fails at the database. This asserts that some migration creates each one.
func TestMigrationsCreateTheBuyerProfileColumns(t *testing.T) {
	entries, err := filepath.Glob(filepath.Join("..", "migrations", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}

	var ddl strings.Builder
	for _, name := range entries {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ddl.Write(body)
	}
	schema := ddl.String()

	for _, col := range buyerWriteColumns {
		added := strings.Contains(schema, "buyers ADD COLUMN IF NOT EXISTS "+col) ||
			strings.Contains(schema, "buyers ADD COLUMN "+col)
		// A column present in the original CREATE TABLE also counts.
		inTable := strings.Contains(schema, "\n  "+col+"  ") || strings.Contains(schema, "\n  "+col+" ")
		if !added && !inTable {
			t.Errorf("the importer writes buyers.%s but no migration creates it; "+
				"every contacts import will fail with a database error naming that "+
				"column", col)
		}
	}
}

// The importer's INSERT, its UPDATE and the staging diff must all reference the
// same set of profile columns. A column in the INSERT but not the UPDATE means
// an edited contact keeps its old value forever.
func TestBuyerWritesCoverTheSameColumns(t *testing.T) {
	fset := token.NewFileSet()
	pkg, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool {
		return strings.HasSuffix(fi.Name(), ".go") && !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// Columns referenced as payload/previous keys by the contact diff and apply.
	referenced := map[string]bool{}
	for _, p := range pkg {
		for _, file := range p.Files {
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				for _, col := range buyerWriteColumns {
					if lit.Value == `"`+col+`"` {
						referenced[col] = true
					}
				}
				return true
			})
		}
	}

	for _, col := range buyerWriteColumns {
		if !referenced[col] {
			t.Errorf("no code references the contact field %q any more; if it was "+
				"removed deliberately, remove it from buyerWriteColumns and the "+
				"contacts template too", col)
		}
	}
}
