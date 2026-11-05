package handlers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// FindCompanies fails closed: an empty WorkspaceID returns no rows rather than
// every row. That is the correct security posture, but it means a literal that
// forgets the workspace is not a wide query -- it is a query that silently
// returns nothing. That is exactly how /orgs, /licences, the pending queue and
// the organisation pickers all reported "no organisations" while organisations
// existed, and why the wizard's create then failed on a NOT NULL column.
//
// This asserts the invariant at the source level so the next new screen cannot
// reintroduce it.
func TestCompanyQueryLiteralsCarryWorkspace(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read handlers directory: %v", err)
	}

	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || !isCompanyQueryType(lit.Type) {
				return true
			}
			checked++
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "WorkspaceID" {
					return true
				}
			}
			t.Errorf("%s: services.CompanyQuery literal does not set WorkspaceID; "+
				"FindCompanies treats an empty workspace as \"no rows\", so this screen will be empty",
				fset.Position(lit.Pos()))
			return true
		})
	}

	if checked == 0 {
		t.Fatal("no services.CompanyQuery literals found; the scan is broken, not the code")
	}
}

func isCompanyQueryType(expr ast.Expr) bool {
	switch typ := expr.(type) {
	case *ast.Ident:
		return typ.Name == "CompanyQuery"
	case *ast.SelectorExpr:
		return typ.Sel.Name == "CompanyQuery"
	}
	return false
}

// The organisation picker is built from the caller's tenant. If it stops taking
// the context, it has no way to resolve a workspace and will fall back to an
// empty list again.
func TestOrgPickerRequiresCallerContext(t *testing.T) {
	const file = "media.go"
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}

	found := false
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "orgPicker" || fn.Recv == nil {
			continue
		}
		found = true
		params := fn.Type.Params.List
		if len(params) != 1 {
			t.Fatalf("orgPicker takes %d parameters, want 1 (tb.Context)", len(params))
		}
		sel, ok := params[0].Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Context" {
			t.Fatalf("orgPicker's parameter is %T, want tb.Context", params[0].Type)
		}
	}
	if !found {
		t.Fatal("no orgPicker method found in media.go; the scan is broken")
	}
}
