package handlers

import (
	"strings"
	"testing"
)

func TestValidateProductEditValueNameLimitUsesCharacters(t *testing.T) {
	if _, err := validateProductEditValue("name", strings.Repeat("ሰ", 200)); err != nil {
		t.Fatalf("200 characters should be accepted: %v", err)
	}
	if _, err := validateProductEditValue("name", strings.Repeat("ሰ", 201)); err == nil {
		t.Fatal("201 characters should be rejected")
	}
}

func TestOrgProductsMenuHasPasteAndView(t *testing.T) {
	short := "abc123def456"
	m := orgProductsMenuMarkup(short, 0, 0)
	var paste, view, edit, create bool
	for _, row := range m.InlineKeyboard {
		for _, b := range row {
			switch b.Data {
			case "orgp:" + short + ":paste":
				paste = true
			case "orgp:" + short + ":view:0":
				view = true
			case "orgp:" + short + ":list:0":
				edit = true
			case "orgp:" + short + ":new":
				create = true
			}
		}
	}
	if !paste || !view || !edit || !create {
		t.Fatalf("menu missing buttons: paste=%v view=%v edit=%v create=%v", paste, view, edit, create)
	}
}
