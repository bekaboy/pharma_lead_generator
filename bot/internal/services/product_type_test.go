package services

import "testing"

func TestProductTypeGeneral(t *testing.T) {
	if !ValidProductType(ProductTypeGeneral) {
		t.Fatal("general must be a valid product type")
	}
	if got := ProductTypeLabel(ProductTypeGeneral); got != "General / no type" {
		t.Errorf("label = %q, want General / no type", got)
	}
	for _, option := range ProductTypeOptions() {
		if option == ProductTypeGeneral {
			t.Error("general is reached through Skip, not offered as a type button")
		}
	}
	if ValidProductType("bogus") {
		t.Error("an unknown product type must be rejected")
	}
}
