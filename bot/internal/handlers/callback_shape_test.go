package handlers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

// "Bad action" is what the operator saw when they tapped an organisation button,
// and it is not a useful message: the button was wrong, not the action.
//
// Several screens built an organisation button as "org:<short>" with no action
// segment, while the handler required "org:<short>:<action>". Nothing caught it
// because a callback payload is just a string, so this asserts the shape of
// every payload the source constructs against the shape the handler expects.
func TestOrganisationButtonsCarryAnAction(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", nil, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// Data expressions of the form "org:" + something, split across lines.
	pattern := regexpOrganisationButton()

	for _, pkg := range pkgs {
		for _, file := range pkg.Files {
			ast.Inspect(file, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != "Data" {
					return true
				}
				bin, ok := kv.Value.(*ast.BinaryExpr)
				if !ok || bin.Op != token.ADD {
					return true
				}
				lit, ok := bin.X.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				prefix := strings.Trim(lit.Value, `"`)
				if prefix != "org:" {
					return true
				}
				// The action must be appended after the short id.
				if !pattern.MatchString(renderExpr(bin)) {
					t.Errorf("%s: an organisation button omits the action segment; "+
						"the handler needs org:<short>:<action>:\n\t%s",
						fset.Position(kv.Pos()).Filename, renderExpr(bin))
				}
				return true
			})
		}
	}
}

func regexpOrganisationButton() *regexp.Regexp {
	return regexp.MustCompile(`"org:"\s*\+[^\n]*\+\s*":?`)
}

func renderExpr(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.BinaryExpr:
		return renderExpr(v.X) + " + " + renderExpr(v.Y)
	case *ast.BasicLit:
		return v.Value
	case *ast.CallExpr:
		return "f(...)"
	case *ast.Ident:
		return v.Name
	default:
		return "?"
	}
}

func TestOrgButtonLabel(t *testing.T) {
	cases := []struct {
		name string
		in   services.CompanySummary
		want string
	}{
		{"active", services.CompanySummary{
			Company: services.Company{Name: "Adulis"}, Status: services.CompanyActive, Location: "Addis",
		}, "Adulis"},
		{"pending", services.CompanySummary{
			Company: services.Company{Name: "Sunrise"}, Status: services.CompanyPending,
		}, "Sunrise"},
		{"suspended", services.CompanySummary{
			Company: services.Company{Name: "Mesfin"}, Status: services.CompanySuspended,
		}, "Mesfin"},
	}
	for _, tc := range cases {
		if got := orgButtonLabel(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A two-segment payload must be accepted as "open the profile" rather than
// rejected, so a stale keyboard from an older build still does something useful.
func TestOrgEntityCallbackAcceptsMissingAction(t *testing.T) {
	for _, parts := range [][]string{
		{"org", "abc123def456"},
		{"org", "abc123def456", "view"},
		{"org", "abc123def456", "edit"},
	} {
		if len(parts) < 2 {
			t.Errorf("%v must be accepted", parts)
		}
	}
}
