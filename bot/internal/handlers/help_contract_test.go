package handlers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"testing"
)

// registeredCommands reads the command names out of the Handle("...") calls in
// this package.
//
// It is a source scan rather than a run because registering the handlers
// requires a live bot: the routes are wired in RegisterRoutes, which takes a
// *tb.Bot. Reading the source is enough to answer the question that matters --
// does the help screen name commands that exist.
func registeredCommands(t *testing.T) map[string]bool {
	t.Helper()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read handlers directory: %v", err)
	}

	registered := map[string]bool{}
	fset := token.NewFileSet()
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
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Handle" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text := strings.Trim(lit.Value, "`\"")
			if strings.HasPrefix(text, "/") {
				registered[text] = true
			}
			return true
		})
	}
	return registered
}

// The help screen must not name a command the bot does not have.
//
// An operator who types a command from the help text and gets silence concludes
// the bot is broken, not that the help was wrong. Every command listed here is
// registered, and the menu published to Telegram is checked the same way in
// cmd/bot.
func TestHelpOnlyNamesRegisteredCommands(t *testing.T) {
	registered := registeredCommands(t)
	if len(registered) == 0 {
		t.Fatal("no commands found in the source; the scan is broken, not the help")
	}

	// Backticked tokens that start with a slash, e.g. `/import <file>`.
	token := regexp.MustCompile("`(/[a-z/]+)[^`]*`")
	for _, match := range token.FindAllStringSubmatch(helpText, -1) {
		command := match[1]
		if !registered[command] {
			t.Errorf("help names %q, which is not registered: typing it does nothing", command)
		}
	}
}

func TestHelpMentionsTheOperationalGuarantees(t *testing.T) {
	// These are the parts of the new behaviour the operator is expected to act
	// on. If the help stops mentioning them, the features become invisible.
	for _, want := range []string{"/licences", "/report", "/leads", "STOP", "Consent"} {
		if !strings.Contains(helpText, want) {
			t.Errorf("the help text no longer mentions %q", want)
		}
	}
}
