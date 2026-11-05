package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Telegram does not sign the body of an update. The secret_token, sent back as
// the X-Telegram-Bot-Api-Secret-Token header, is the only thing that proves an
// update came from Telegram, and telebot checks it only when the Webhook struct
// carries one: `if h.SecretToken != "" && header != h.SecretToken`.
//
// With no secret, nothing authenticated the endpoint. Anyone who knew the URL
// could POST an update whose from.id was an admin's user id and be treated as
// that admin — creating organisations, importing data, and sending messages to
// real recipients. The URL is not a secret; it is in the webhook registration
// and in every log line that prints it.
//
// The poller is constructed inline and needs a live bot to exercise, so this
// asserts the wiring on the source: the webhook literal must take its
// SecretToken from the configuration, not be left with the zero value.
func TestWebhookRegistersSecretToken(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}

	var (
		sawWebhook bool
		wired      bool
	)

	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Webhook" {
			return true
		}
		sawWebhook = true

		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "SecretToken" {
				continue
			}
			value, ok := kv.Value.(*ast.SelectorExpr)
			if !ok {
				t.Errorf("the webhook's SecretToken is set from something other than "+
					"the configuration, at %s", fset.Position(kv.Pos()))
				return true
			}
			if value.Sel.Name != "TelegramWebhookSecret" {
				t.Errorf("the webhook's SecretToken should come from "+
					"cfg.TelegramWebhookSecret, got cfg.%s at %s",
					value.Sel.Name, fset.Position(kv.Pos()))
				return true
			}
			wired = true
		}
		return true
	})

	if !sawWebhook {
		t.Fatal("no tb.Webhook literal found in main.go; this check needs updating")
	}
	if !wired {
		t.Fatal("the Telegram webhook is built without a SecretToken, so any update " +
			"posted to the webhook URL is accepted as genuine and an attacker can " +
			"name themselves an admin in the request body")
	}
}
