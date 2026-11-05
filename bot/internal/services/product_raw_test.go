package services

import (
	"strings"
	"testing"
	"time"
)

func TestPatchRawFieldReplacesAndPreservesListMarker(t *testing.T) {
	raw := "5. Amyn 250 Capsule (Amoxicillin 250 mg capsule)\n💰370 Birr\n📦 150 pk\n⏰ 05/2029"

	got := PatchRawField(raw, "name", "Amyn 500 Capsule")
	if !strings.HasPrefix(got, "5. Amyn 500 Capsule") {
		t.Errorf("name patch lost marker: %q", got)
	}
	if got := PatchRawField(raw, "price", "400"); !strings.Contains(got, "💰400") {
		t.Errorf("price patch = %q", got)
	}
	if got := PatchRawField(raw, "pack_size", "200 pk"); !strings.Contains(got, "📦 200 pk") {
		t.Errorf("pack patch = %q", got)
	}
	if got := PatchRawField(raw, "expiry_date", "2029-06-30"); !strings.Contains(got, "⏰ 2029-06-30") {
		t.Errorf("expiry patch = %q", got)
	}
}

func TestPatchRawFieldAppendsAndClears(t *testing.T) {
	raw := "Amyn 250 mg tablet\nBrand: Old"
	if got := PatchRawField(raw, "brand", "New"); !strings.Contains(got, "Brand: New") || strings.Contains(got, "Old") {
		t.Errorf("brand replace = %q", got)
	}
	if got := PatchRawField(raw, "notes", "Keep dry"); !strings.Contains(got, "Notes: Keep dry") {
		t.Errorf("notes append = %q", got)
	}
	if got := PatchRawField(raw, "brand", ""); strings.Contains(got, "Brand:") {
		t.Errorf("brand clear = %q", got)
	}
}

func TestPatchRawFieldEquipmentInfo(t *testing.T) {
	raw := "Digital thermometer\nModel: Old model"
	got := PatchRawField(raw, "equipment_info", "Non-contact infrared")
	if !strings.Contains(got, "Model/Spec: Non-contact infrared") || strings.Contains(got, "Old model") {
		t.Errorf("equipment info replace = %q", got)
	}
	if got := PatchRawField(raw, "equipment_info", ""); strings.Contains(got, "Model") {
		t.Errorf("equipment info clear = %q", got)
	}
}

func TestSynthesizeRawBlock(t *testing.T) {
	expiry := time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	p := &MedicineListItem{
		Name: "Amyn 250 Capsule", Brand: "Amyn", GenericName: "Amoxicillin",
		Strength: "250 mg", DosageForm: "capsule", Manufacturer: "GSK",
		OriginCountry: "UK", PackSize: "150 pk", Price: 370, ExpiryDate: &expiry,
		UnitsPerBox: 10, BoxesPerCarton: 5, StockQty: 300,
		ProductType: ProductTypeMedicine, Notes: "Keep dry",
		EquipmentInfo: "Non-contact infrared",
	}
	got := SynthesizeRawBlock(p)
	for _, want := range []string{
		"Amyn 250 Capsule", "Brand: Amyn", "Generic: Amoxicillin", "Strength: 250 mg",
		"Form: capsule", "Manufacturer: GSK", "Origin: UK", "Pack: 150 pk",
		"Price: 370.00", "Expiry: 2027-06-30", "Units per box: 10",
		"Boxes per carton: 5", "Stock: 300", "Type: medicine", "Model/Spec: Non-contact infrared",
		"Notes: Keep dry",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("synthesized block missing %q:\n%s", want, got)
		}
	}
}
