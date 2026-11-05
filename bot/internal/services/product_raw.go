package services

import (
	"fmt"
	"regexp"
	"strings"
)

var rawListMarkerRE = regexp.MustCompile(`^\s*(?:\(\d+\)|\d+[.)])\s*`)

func PatchRawField(raw, key, value string) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	value = strings.TrimSpace(value)
	lines := strings.Split(raw, "\n")

	switch key {
	case "name":
		if value == "" {
			return raw
		}
		for i, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			lines[i] = rawListMarkerRE.FindString(line) + value
			return strings.Join(lines, "\n")
		}
		return raw

	case "brand":
		return patchRawLabelled(lines, value, "Brand", nil)
	case "generic_name":
		return patchRawLabelled(lines, value, "Generic", nil)
	case "strength":
		return patchRawLabelled(lines, value, "Strength", nil)
	case "dosage_form":
		return patchRawLabelled(lines, value, "Form", nil)
	case "equipment_info":
		return patchRawLabelled(lines, value, "Model/Spec", func(line string) bool {
			return lineHasLabel(line, "Model/Spec") || lineHasLabel(line, "Model") ||
				lineHasLabel(line, "Spec") || lineHasLabel(line, "Equipment info")
		})
	case "manufacturer":
		return patchRawLabelled(lines, value, "Manufacturer", nil)
	case "origin_country":
		return patchRawLabelled(lines, value, "Origin", nil)
	case "stock_qty":
		return patchRawLabelled(lines, value, "Stock", nil)
	case "units_per_box":
		return patchRawLabelled(lines, value, "Units per box", nil)
	case "boxes_per_carton":
		return patchRawLabelled(lines, value, "Boxes per carton", nil)
	case "notes":
		return patchRawLabelled(lines, value, "Notes", nil)

	case "pack_size":
		return patchRawLabelled(lines, value, "Pack", func(line string) bool {
			return strings.Contains(line, "📦") || lineHasLabel(line, "Pack") || lineHasLabel(line, "CTN")
		})
	case "expiry_date":
		return patchRawLabelled(lines, value, "Expiry", func(line string) bool {
			return strings.ContainsAny(line, "⏰📅") || lineHasLabel(line, "Exp") || lineHasLabel(line, "Expiry")
		})
	case "price":
		return patchRawLabelled(lines, value, "Price", func(line string) bool {
			return strings.Contains(line, "💰") || lineHasLabel(line, "Price")
		})
	}
	return raw
}

func patchRawLabelled(lines []string, value, label string, match func(string) bool) string {
	if match == nil {
		match = func(line string) bool { return lineHasLabel(line, label) }
	}
	for i, line := range lines {
		if !match(line) {
			continue
		}
		if value == "" {
			lines = append(lines[:i], lines[i+1:]...)
			return strings.Join(lines, "\n")
		}
		prefix := ""
		if strings.Contains(line, "💰") {
			prefix = "💰"
		} else if strings.Contains(line, "⏰") {
			prefix = "⏰ "
		} else if strings.Contains(line, "📅") {
			prefix = "📅 "
		} else if strings.Contains(line, "📦") {
			prefix = "📦 "
		}
		if prefix != "" {
			lines[i] = prefix + value
		} else {
			lines[i] = label + ": " + value
		}
		return strings.Join(lines, "\n")
	}
	if value == "" {
		return strings.Join(lines, "\n")
	}
	return appendRawLine(lines, label+": "+value)
}

func appendRawLine(lines []string, line string) string {
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = append(lines[:len(lines)-1], line, "")
	} else {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func lineHasLabel(line, label string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	label = strings.ToLower(label)
	return lower == label ||
		strings.HasPrefix(lower, label+":") ||
		strings.HasPrefix(lower, label+" ")
}

func SynthesizeRawBlock(m *MedicineListItem) string {
	if m == nil {
		return ""
	}
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = strings.TrimSpace(m.EquipmentName)
	}
	if name == "" {
		name = strings.TrimSpace(m.Brand)
	}
	if name == "" {
		name = "Unnamed product"
	}
	lines := []string{name}
	if m.GenericName != "" {
		lines = append(lines, "Generic: "+m.GenericName)
	}
	if m.Brand != "" {
		lines = append(lines, "Brand: "+m.Brand)
	}
	if m.Strength != "" {
		lines = append(lines, "Strength: "+m.Strength)
	}
	if m.DosageForm != "" {
		lines = append(lines, "Form: "+m.DosageForm)
	}
	if m.EquipmentInfo != "" {
		lines = append(lines, "Model/Spec: "+m.EquipmentInfo)
	}
	if m.Manufacturer != "" {
		lines = append(lines, "Manufacturer: "+m.Manufacturer)
	}
	if m.OriginCountry != "" {
		lines = append(lines, "Origin: "+m.OriginCountry)
	}
	if m.PackSize != "" {
		lines = append(lines, "Pack: "+m.PackSize)
	}
	if m.Price > 0 {
		lines = append(lines, fmt.Sprintf("Price: %.2f", m.Price))
	}
	if m.ExpiryDate != nil {
		lines = append(lines, "Expiry: "+m.ExpiryDate.Format("2006-01-02"))
	}
	if m.UnitsPerBox > 0 {
		lines = append(lines, fmt.Sprintf("Units per box: %d", m.UnitsPerBox))
	}
	if m.BoxesPerCarton > 0 {
		lines = append(lines, fmt.Sprintf("Boxes per carton: %d", m.BoxesPerCarton))
	}
	if m.StockQty > 0 {
		lines = append(lines, fmt.Sprintf("Stock: %d", m.StockQty))
	}
	if m.ProductType != "" {
		lines = append(lines, "Type: "+m.ProductType)
	}
	if m.Notes != "" {
		lines = append(lines, "Notes: "+m.Notes)
	}
	return strings.Join(lines, "\n")
}
