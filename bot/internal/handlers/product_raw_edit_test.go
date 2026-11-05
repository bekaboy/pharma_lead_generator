package handlers

import (
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/importer"
	"github.com/httpsms/telegram-bot/internal/services"
)

func rawTestProduct() *services.MedicineListItem {
	expiry := time.Date(2029, 5, 31, 0, 0, 0, 0, time.UTC)
	return &services.MedicineListItem{
		ID: "p1", CompanyID: "c1", Name: "Amyn 250 Capsule (Amoxicillin 250 mg capsule)",
		Brand: "Amyn", GenericName: "Amoxicillin", Strength: "250 mg",
		DosageForm: "capsule", PackSize: "150 pk", Price: 370,
		ExpiryDate: &expiry, ProductType: services.ProductTypeMedicine,
		Manufacturer: "GSK",
	}
}

func mustParseRaw(t *testing.T, block string) *importer.PastedProduct {
	t.Helper()
	parsed, err := importer.ParseProductBlock(block)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return parsed
}

func TestBuildRawEditUpdatesOnlyChangedFields(t *testing.T) {
	old := rawTestProduct()
	parsed := mustParseRaw(t, `5. Amyn 250 Capsule (Amoxicillin 250 mg capsule)
💰400 Birr
📦 150 pk
⏰ 05/2029`)

	updates, changes := buildRawEditUpdates(old, parsed, "old raw")
	if updates["price"] != "400.00" {
		t.Errorf("price update = %q", updates["price"])
	}
	if updates["raw_text"] == "" {
		t.Error("raw_text should be saved")
	}
	for _, key := range []string{"name", "brand", "generic_name", "strength", "dosage_form", "pack_size", "expiry_date", "product_type"} {
		if _, ok := updates[key]; ok {
			t.Errorf("unchanged field %q should not be in the update", key)
		}
	}
	if len(changes) != 1 || changes[0][0] != "Price" {
		t.Errorf("changes = %#v", changes)
	}
}

func TestBuildRawEditUpdatesClearsExplicitField(t *testing.T) {
	old := rawTestProduct()
	parsed := mustParseRaw(t, `Amyn 250 Capsule (Amoxicillin 250 mg capsule)
Manufacturer: -
💰370 Birr
📦 150 pk
⏰ 05/2029`)

	updates, changes := buildRawEditUpdates(old, parsed, "old raw")
	if value, ok := updates["manufacturer"]; !ok || value != "" {
		t.Errorf("manufacturer clear = %q, present=%v", value, ok)
	}
	if parsed.Product.GenericName != "Amoxicillin" {
		t.Errorf("generic should remain inferred when not cleared, got %q", parsed.Product.GenericName)
	}
	found := false
	for _, ch := range changes {
		if ch[0] == "Manufacturer" && ch[1] == "GSK" && ch[2] == "" {
			found = true
		}
	}
	if !found {
		t.Errorf("manufacturer change missing: %#v", changes)
	}
}

func TestBuildRawEditUpdatesClearsWithoutReinferring(t *testing.T) {
	old := rawTestProduct()
	parsed := mustParseRaw(t, `Amyn 250 Capsule (Amoxicillin 250 mg capsule)
Generic: -
Brand: -
Strength: -
Form: -
💰370 Birr
📦 150 pk
⏰ 05/2029`)

	updates, _ := buildRawEditUpdates(old, parsed, "old raw")
	for _, key := range []string{"generic_name", "brand", "strength", "dosage_form"} {
		if value, ok := updates[key]; !ok || value != "" {
			t.Errorf("%s clear = %q, present=%v", key, value, ok)
		}
	}
}

func TestBuildRawEditUpdatesNameChange(t *testing.T) {
	old := rawTestProduct()
	parsed := mustParseRaw(t, `5. Amyn 500 Capsule (Amoxicillin 500 mg capsule)
💰370 Birr
📦 150 pk
⏰ 05/2029`)

	updates, changes := buildRawEditUpdates(old, parsed, "old raw")
	if updates["name"] != "Amyn 500 Capsule (Amoxicillin 500 mg capsule)" {
		t.Errorf("name update = %q", updates["name"])
	}
	found := false
	for _, ch := range changes {
		if ch[0] == "Name" {
			found = true
		}
	}
	if !found {
		t.Errorf("name change missing: %#v", changes)
	}
}

func TestBuildRawEditUpdatesRawOnly(t *testing.T) {
	old := rawTestProduct()
	parsed := mustParseRaw(t, `Amyn 250 Capsule (Amoxicillin 250 mg capsule)
💰370 Birr
📦 150 pk
⏰ 05/2029`)

	updates, changes := buildRawEditUpdates(old, parsed, "different old raw")
	if len(changes) != 0 {
		t.Errorf("changes = %#v, want none", changes)
	}
	if updates["raw_text"] == "" {
		t.Error("raw-only edit should still save the new block")
	}
}

func TestRawEditorHTMLEscapesProductAndBlock(t *testing.T) {
	got := rawEditorPromptHTML(`A <b>product</b>`, `intro & test`, `<script>alert(1)</script>`)
	if strings.Contains(got, "<script>") || strings.Contains(got, "<b>product</b>") {
		t.Fatalf("unescaped HTML in prompt: %s", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") || !strings.Contains(got, "A &lt;b&gt;product&lt;/b&gt;") {
		t.Fatalf("expected escaped entities: %s", got)
	}
}

func TestRawDisplayHTMLEscapesBlock(t *testing.T) {
	got := rawDisplayHTML(`A & B`, `Price < 10`, "stored")
	if strings.Contains(got, "Price < 10") || !strings.Contains(got, "Price &lt; 10") {
		t.Fatalf("block not escaped: %s", got)
	}
}
