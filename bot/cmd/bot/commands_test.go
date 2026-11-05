package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Every command published in the Telegram menu must exist.
//
// The menu is what the operator sees when they type "/". A name in it that the
// bot does not handle is worse than an empty menu: they tap it, nothing happens,
// and they stop trusting the rest of the buttons.
func TestMenuCommandsAreRegistered(t *testing.T) {
	registered := registeredHandlerCommands(t)
	if len(registered) == 0 {
		t.Fatal("no commands found in the handlers; the scan is broken, not the menu")
	}

	for _, cmd := range publicCommands() {
		if !registered["/"+cmd.Text] {
			t.Errorf("the menu offers /%s, which no handler registers: tapping it does nothing", cmd.Text)
		}
	}
}

// TestMenuIsShortEnough keeps the menu to the commands worth discovering.
//
// A menu that mirrors every registered command buries the six that matter:
// product/add, org/setup and the import steps are reached from a flow, and
// listing them makes the operator read a wall of text to find /import/apply.
func TestMenuIsShortEnough(t *testing.T) {
	if n := len(publicCommands()); n > 20 {
		t.Errorf("the command menu has %d entries; keep it to the discoverable ones", n)
	}
}

// TestCommandsAreRegisteredOnce catches the silent replacement telebot does
// when two handlers claim the same command: the later registration wins and the
// earlier one becomes dead code, which is exactly how the owner catalogue once
// replaced the admin catalogue at /products.
func TestCommandsAreRegisteredOnce(t *testing.T) {
	dir := filepath.Join("..", "..", "internal", "handlers")
	entries, err := parserDir(dir)
	if err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}
	counts := map[string]int{}
	fset := token.NewFileSet()
	for _, name := range entries {
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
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
				counts[text]++
			}
			return true
		})
	}
	for command, n := range counts {
		if n > 1 {
			t.Errorf("%s is registered %d times; telebot keeps only the last", command, n)
		}
	}
}

func registeredHandlerCommands(t *testing.T) map[string]bool {
	t.Helper()

	dir := filepath.Join("..", "..", "internal", "handlers")
	entries, err := parserDir(dir)
	if err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}

	registered := map[string]bool{}
	fset := token.NewFileSet()
	for _, name := range entries {
		path := filepath.Join(dir, name)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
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

func parserDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}
