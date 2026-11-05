package handlers

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	tb "gopkg.in/telebot.v4"
)

// Telegram resolves a reply_markup carrying both remove_keyboard and
// inline_keyboard in favour of removing the keyboard. The inline buttons are
// then silently dropped and the operator sees a bare text message.
//
// That exact mistake shipped once: the dashboard built its buttons correctly,
// then set RemoveKeyboard on the same markup, and the operator reported that
// the dashboard had no buttons at all. Nothing failed, no test failed, and the
// message was delivered.
//
// A unit test cannot catch it, because the handler needs a live tb.Context. So
// the check is on the source: find every composite literal or assignment that
// puts RemoveKeyboard on a markup which also receives Inline buttons.
func TestNoMarkupCombinesRemoveKeyboardWithInline(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	for pkgName, pkg := range pkgs {
		for path, file := range pkg.Files {
			// A markup local that gets inline buttons.
			inlineMarkups := map[string]bool{}
			// A markup local that gets RemoveKeyboard.
			removeMarkups := map[string]bool{}

			ast.Inspect(file, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.AssignStmt:
					if len(v.Lhs) == 1 && isSelectorField(v.Lhs[0], "RemoveKeyboard") {
						if name, ok := v.Lhs[0].(*ast.Ident); ok {
							removeMarkups[name.Name] = true
						}
					}
				case *ast.CompositeLit:
					// tb.ReplyMarkup{...}
					if !isSelectorType(v.Type, "ReplyMarkup") {
						return true
					}
					if elt, ok := v.Type.(*ast.SelectorExpr); ok {
						if name, ok := elt.X.(*ast.Ident); ok {
							// tb.ReplyMarkup{ReplyKeyboard: ..., InlineKeyboard: ...}
							fields := map[string]bool{}
							for _, e := range v.Elts {
								if kv, ok := e.(*ast.KeyValueExpr); ok {
									if id, ok := kv.Key.(*ast.Ident); ok {
										fields[id.Name] = true
									}
								}
							}
							if fields["RemoveKeyboard"] && fields["InlineKeyboard"] {
								t.Errorf("%s:%d: tb.ReplyMarkup sets both RemoveKeyboard and "+
									"InlineKeyboard; Telegram drops the buttons",
									relPath(fset, path), fset.Position(v.Pos()).Line)
							}
							_ = name
						}
					}
				}
				return true
			})

			for name := range removeMarkups {
				if inlineMarkups[name] {
					t.Errorf("%s: markup %q is given both RemoveKeyboard and inline buttons; "+
						"Telegram will drop the buttons", relPath(fset, path), name)
				}
			}

			_ = pkgName
		}
	}
}

// The dashboard is the screen this was found on, so assert it directly rather
// than relying on the source scan alone.
func TestDashboardSendsInlineButtons(t *testing.T) {
	for _, resuming := range []bool{false, true} {
		for _, pending := range []bool{false, true} {
			t.Run(fmt.Sprintf("resuming=%v/pending=%v", resuming, pending), func(t *testing.T) {
				assertDashboard(t, dashboardMarkup(resuming, pending), resuming, pending)
			})
		}
	}
}

func assertDashboard(t *testing.T, markup *tb.ReplyMarkup, resuming, pending bool) {
	t.Helper()
	if markup == nil {
		t.Fatal("dashboardMarkup returned nil")
	}
	if markup.RemoveKeyboard {
		t.Error("the dashboard must not set RemoveKeyboard: the inline buttons are discarded")
	}
	if len(markup.InlineKeyboard) == 0 {
		t.Fatal("the dashboard has no inline buttons")
	}
	// Five rows, plus one for whichever resumable or approval action is active.
	// ReplyMarkup.Inline assigns rather than appends, so building the grid with a
	// call per row left only the last one, which read as missing buttons rather
	// than as a bug.
	wantRows := 5
	if resuming || pending {
		wantRows = 6
	}
	if got := len(markup.InlineKeyboard); got != wantRows {
		t.Errorf("dashboard has %d button rows, want %d", got, wantRows)
	}

	want := map[string]bool{
		dashNewOrg: false, dashReport: false,
		dashNewProduct: false, dashContacts: false,
		dashImport: false, dashChannel: false, dashOrgs: false,
		dashStaff: false, dashLicences: false, dashProductSearch: false,
	}
	if resuming {
		want[dashResume] = false
	}
	if pending {
		want[dashPending] = false
	}
	for _, row := range markup.InlineKeyboard {
		for _, b := range row {
			if _, tracked := want[b.Data]; tracked {
				want[b.Data] = true
			}
		}
	}
	for data, present := range want {
		if !present {
			t.Errorf("dashboard is missing a button for %q (resuming=%v, pending=%v)",
				data, resuming, pending)
		}
	}
	if !resuming {
		for _, row := range markup.InlineKeyboard {
			for _, b := range row {
				if b.Data == dashResume {
					t.Errorf("dashboard shows %q while nothing is in progress", dashResume)
				}
			}
		}
	}
	if !pending {
		for _, row := range markup.InlineKeyboard {
			for _, b := range row {
				if b.Data == dashPending {
					t.Errorf("dashboard shows %q while nothing is waiting", dashPending)
				}
			}
		}
	}
}

func isSelectorField(e ast.Expr, field string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == field
}

func isSelectorType(e ast.Expr, typeName string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == typeName
}

func relPath(fset *token.FileSet, path string) string {
	if pos := fset.Position(token.Pos(1)); pos.Filename != "" {
		return pos.Filename
	}
	return path
}

// Every admin screen must end somewhere pressable.
//
// A screen that answers a button with a line of text naming a command, or with
// nothing at all, is a dead end: the operator is left reading instead of
// pressing. The dashboard originally had no visible buttons at all for two
// separate reasons, so this walks the navigation helpers and asserts each one
// produces rows.
func TestNavigationHelpersProduceButtons(t *testing.T) {
	cases := []struct {
		name string
		m    *tb.ReplyMarkup
	}{
		{"onboardingButtons", onboardingButtons()},
		{"errorButtons(nil)", errorButtons("")},
		{"errorButtons(retry)", errorButtons(dashOrgs)},
		{"nextStepHint", nextStepHint("go", dashNewOrg)},
		{"dashboardMarkup", dashboardMarkup(false, false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.m.InlineKeyboard) == 0 {
				t.Fatal("no buttons")
			}
			if tc.m.RemoveKeyboard {
				t.Error("sets RemoveKeyboard alongside inline buttons")
			}
		})
	}
}

// inlineRow must append. telebot's own Inline assigns, which cost this bot three
// rows of dashboard buttons and the pagination row on every list.
func TestInlineRowAppends(t *testing.T) {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "a", Data: "x"})
	inlineRow(m, tb.Btn{Text: "b", Data: "y"})
	inlineRow(m, tb.Btn{Text: "c", Data: "z"})

	if len(m.InlineKeyboard) != 3 {
		t.Fatalf("got %d rows, want 3", len(m.InlineKeyboard))
	}
	for i, want := range []string{"x", "y", "z"} {
		if got := m.InlineKeyboard[i][0].Data; got != want {
			t.Errorf("row %d has data %q, want %q", i, got, want)
		}
	}
}

// A button with neither callback data nor a URL cannot be an inline button.
// telebot panics on it inside Inline; inlineRow must drop it rather than take
// the screen down with it.
func TestInlineRowSkipsMalformedButton(t *testing.T) {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "no destination"})
	if len(m.InlineKeyboard) != 0 {
		t.Errorf("a button with no data or URL should be dropped, got %d rows", len(m.InlineKeyboard))
	}
	inlineRow(m, tb.Btn{Text: "ok", Data: "d"}, tb.Btn{Text: "bad"})
	if len(m.InlineKeyboard) != 1 || len(m.InlineKeyboard[0]) != 1 {
		t.Errorf("expected one usable button, got %+v", m.InlineKeyboard)
	}
}

func TestInlineRowsBuildsMultiRow(t *testing.T) {
	m := inlineRows(
		[]tb.Btn{{Text: "1", Data: "a"}},
		[]tb.Btn{{Text: "2", Data: "b"}, {Text: "3", Data: "c"}},
	)
	if len(m.InlineKeyboard) != 2 {
		t.Fatalf("got %d rows, want 2", len(m.InlineKeyboard))
	}
	if len(m.InlineKeyboard[1]) != 2 {
		t.Errorf("second row has %d buttons, want 2", len(m.InlineKeyboard[1]))
	}
}
