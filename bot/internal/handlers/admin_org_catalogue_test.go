package handlers

import (
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestCatalogueProductBlockShowsStructuredFieldsAndRaw(t *testing.T) {
	expiry := time.Date(2029, 5, 31, 0, 0, 0, 0, time.UTC)
	p := services.MedicineListItem{
		ID: "p1", Name: "Amyn 250 Capsule", ProductType: services.ProductTypeMedicine,
		PromotionStatus: services.PromotionApproved, GenericName: "Amoxicillin",
		Brand: "Amyn", Strength: "250 mg", DosageForm: "capsule",
		Manufacturer: "GSK", PackSize: "150 pk", OriginCountry: "UK",
		Price: 370, StockQty: 300, ExpiryDate: &expiry, HasImage: true,
		UnitsPerBox: 10, BoxesPerCarton: 5, Notes: "Keep dry",
	}
	got := catalogueProductBlock(p, "5. Amyn 250 Capsule\n💰370 Birr")
	for _, want := range []string{
		"Amyn 250 Capsule", "Type: Medicine", "Status: approved",
		"Generic: Amoxicillin", "Brand: Amyn", "Strength: 250 mg",
		"Form: capsule", "Manufacturer: GSK", "Pack: 150 pk",
		"Origin: UK", "Price: 370.00 ETB", "Stock: 300 in stock",
		"Expiry: 2029-05-31", "Notes: Keep dry", "Image: yes",
		"Original: 5. Amyn 250 Capsule",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("catalogue block missing %q:\n%s", want, got)
		}
	}
}

func TestCatalogueProductBlockShowsEquipmentFields(t *testing.T) {
	p := services.MedicineListItem{
		ID: "e1", Name: "Digital thermometer", ProductType: services.ProductTypeEquipment,
		EquipmentName: "Digital thermometer", EquipmentInfo: "Non-contact infrared",
	}
	got := catalogueProductBlock(p, "")
	for _, want := range []string{"Type: Equipment", "Model/Spec: Non-contact infrared"} {
		if !strings.Contains(got, want) {
			t.Errorf("catalogue block missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Equipment:") {
		t.Errorf("equipment name should not duplicate the product name:\n%s", got)
	}
}

func TestCatalogueProductBlockMarksEmptyValues(t *testing.T) {
	p := services.MedicineListItem{Name: "Unknown", ProductType: services.ProductTypeGeneral}
	got := catalogueProductBlock(p, "")
	for _, want := range []string{"Price: not set", "Stock: out of stock", "Image: none"} {
		if !strings.Contains(got, want) {
			t.Errorf("catalogue block missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Original:") {
		t.Errorf("empty raw text should not add an Original line:\n%s", got)
	}
}
