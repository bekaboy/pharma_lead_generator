package importer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/httpsms/telegram-bot/internal/services"
)

const (
	maxPasteBlocks     = 100
	maxPasteBlockChars = 3500
	maxPasteNameChars  = 200
)

type PastedProduct struct {
	Product  services.Medicine
	Fields   map[string]bool
	Warnings []RowError
}

type PasteResult struct {
	Rows     []PastedProduct
	Rejected []RowError
	Warnings []RowError
}

var (
	numberedStartRE = regexp.MustCompile(`^\s*(?:\(\d+\)|\d+[.)])\s+\S`)
	listMarkerRE    = regexp.MustCompile(`^\s*(?:\(\d+\)|\d+[.)])\s*`)
	strengthRE      = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?\s*(?:mg|mcg|µg|ug|g|kg|ml|l|%|iu)(?:\s*/\s*\d+(?:\.\d+)?\s*(?:ml|l|g|kg))?\b`)
	numberRE        = regexp.MustCompile(`-?\d[\d,]*(?:\.\d+)?`)
	barePriceRE     = regexp.MustCompile(`^\s*-?\d[\d,]*(?:\.\d+)?\s*$`)
	formRE          = regexp.MustCompile(`(?i)\b(tablets?|tabs?|capsules?|caps?|syrups?|suspensions?|susp|injections?|inj|ointments?|creams?|drops?|inhalers?)\b`)
	oralRE          = regexp.MustCompile(`(?i)\boral\b`)
)

func ParsePastedProducts(text string) (*PasteResult, error) {
	text = normalizePasteText(text)
	blocks, warnings, err := splitPasteBlocks(text)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("the message is empty")
	}
	if len(blocks) > maxPasteBlocks {
		return nil, fmt.Errorf("too many products in one message; paste at most %d at a time", maxPasteBlocks)
	}

	res := &PasteResult{Warnings: warnings}
	seen := make(map[string]int, len(blocks))
	for i, block := range blocks {
		row := i + 1
		if utf8.RuneCountInString(block.raw) > maxPasteBlockChars {
			res.Rejected = append(res.Rejected, RowError{
				Row: row, Msg: fmt.Sprintf("product block is too long (max %d characters)", maxPasteBlockChars),
			})
			continue
		}
		parsed, err := ParseProductBlock(block.raw)
		if err != nil {
			res.Rejected = append(res.Rejected, RowError{Row: row, Msg: err.Error()})
			continue
		}
		for j := range parsed.Warnings {
			parsed.Warnings[j].Row = row
		}
		res.Warnings = append(res.Warnings, parsed.Warnings...)

		key := services.NormalizeProductName(parsed.Product.Name)
		if first, ok := seen[key]; ok {
			res.Rejected = append(res.Rejected, RowError{
				Row: row, Field: "name", Value: parsed.Product.Name,
				Msg: fmt.Sprintf("duplicate of product %d in this paste", first),
			})
			continue
		}
		seen[key] = row
		res.Rows = append(res.Rows, *parsed)
	}
	return res, nil
}

func ParseProductBlock(block string) (*PastedProduct, error) {
	lines := trimBlankLines(strings.Split(normalizePasteText(block), "\n"))
	if len(lines) == 0 {
		return nil, fmt.Errorf("the product block is empty")
	}
	raw := strings.Join(lines, "\n")
	if utf8.RuneCountInString(raw) > maxPasteBlockChars {
		return nil, fmt.Errorf("product block is too long (max %d characters)", maxPasteBlockChars)
	}

	out := &PastedProduct{Fields: make(map[string]bool)}
	out.Product.RawText = raw

	var nameLine string
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || isMetadataLine(t) {
			continue
		}
		nameLine = strings.TrimSpace(listMarkerRE.ReplaceAllString(t, ""))
		break
	}
	if nameLine == "" {
		return nil, fmt.Errorf("could not find a product name")
	}
	if utf8.RuneCountInString(nameLine) > maxPasteNameChars {
		return nil, fmt.Errorf("product name is too long (max %d characters)", maxPasteNameChars)
	}
	out.Product.Name = nameLine
	out.Fields["name"] = true

	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		lower := strings.ToLower(t)

		switch {
		case isPriceLine(t):
			out.Fields["price"] = true
			value := stripLabelValue(stripEmoji(t), "price")
			if isClearValue(value) {
				out.Product.Price = 0
				continue
			}
			price, err := parsePastedPrice(t)
			if err != nil {
				delete(out.Fields, "price")
				out.Warnings = append(out.Warnings, RowError{
					Field: "price", Value: t, Msg: err.Error(),
				})
			} else {
				out.Product.Price = price
			}

		case isExpiryLine(t):
			out.Fields["expiry_date"] = true
			value := stripLabelValue(stripEmoji(t), "expiry", "exp")
			if isClearValue(value) {
				out.Product.ExpiryDate = nil
				continue
			}
			expiry, err := services.ParseExpiry(value)
			if err != nil {
				delete(out.Fields, "expiry_date")
				out.Warnings = append(out.Warnings, RowError{
					Field: "expiry_date", Value: value, Msg: err.Error(),
				})
			} else {
				out.Product.ExpiryDate = &expiry
			}

		case isPackLine(t):
			out.Fields["pack_size"] = true
			value := stripLabelValue(stripEmoji(t), "pack size", "pack")
			if isClearValue(value) {
				value = ""
			}
			out.Product.PackSize = value

		case startsWithLabel(lower, "stock") || startsWithLabel(lower, "qty"):
			out.Fields["stock_qty"] = true
			value := stripLabelValue(t, "stock", "qty")
			if isClearValue(value) {
				out.Product.StockQty = 0
				continue
			}
			before := len(out.Warnings)
			out.Product.StockQty, out.Warnings = parseOptionalInt(
				out.Product.StockQty, value, "stock_qty", out.Warnings)
			if len(out.Warnings) > before {
				delete(out.Fields, "stock_qty")
			}

		case startsWithLabel(lower, "units per box") || strings.HasPrefix(lower, "units/box"):
			out.Fields["units_per_box"] = true
			value := stripLabelValue(t, "units per box", "units/box")
			if isClearValue(value) {
				out.Product.UnitsPerBox = 0
				continue
			}
			before := len(out.Warnings)
			out.Product.UnitsPerBox, out.Warnings = parseOptionalInt(
				out.Product.UnitsPerBox, value, "units_per_box", out.Warnings)
			if len(out.Warnings) > before {
				delete(out.Fields, "units_per_box")
			}

		case startsWithLabel(lower, "boxes per carton") || strings.HasPrefix(lower, "boxes/carton"):
			out.Fields["boxes_per_carton"] = true
			value := stripLabelValue(t, "boxes per carton", "boxes/carton")
			if isClearValue(value) {
				out.Product.BoxesPerCarton = 0
				continue
			}
			before := len(out.Warnings)
			out.Product.BoxesPerCarton, out.Warnings = parseOptionalInt(
				out.Product.BoxesPerCarton, value, "boxes_per_carton", out.Warnings)
			if len(out.Warnings) > before {
				delete(out.Fields, "boxes_per_carton")
			}

		case startsWithLabel(lower, "manufacturer") || startsWithLabel(lower, "mfg"):
			out.Fields["manufacturer"] = true
			out.Product.Manufacturer = clearableValue(t, "manufacturer", "mfg")

		case startsWithLabel(lower, "origin") || startsWithLabel(lower, "manufactured in"):
			out.Fields["origin_country"] = true
			out.Product.OriginCountry = clearableValue(t, "origin", "manufactured in")

		case startsWithLabel(lower, "generic"):
			out.Fields["generic_name"] = true
			out.Product.GenericName = clearableValue(t, "generic")

		case startsWithLabel(lower, "brand"):
			out.Fields["brand"] = true
			out.Product.Brand = clearableValue(t, "brand")

		case startsWithLabel(lower, "strength"):
			out.Fields["strength"] = true
			out.Product.Strength = clearableValue(t, "strength")

		case startsWithLabel(lower, "form"):
			out.Fields["dosage_form"] = true
			value := clearableValue(t, "form")
			out.Product.DosageForm = normalizeForm(value)
			if value != "" && out.Product.DosageForm == "" {
				delete(out.Fields, "dosage_form")
				out.Warnings = append(out.Warnings, RowError{
					Field: "dosage_form", Value: t, Msg: "unrecognised dosage form",
				})
			}

		case startsWithLabel(lower, "model/spec") || startsWithLabel(lower, "model") ||
			startsWithLabel(lower, "spec") || startsWithLabel(lower, "equipment info"):
			out.Fields["equipment_info"] = true
			out.Product.EquipmentInfo = clearableValue(t, "model/spec", "model", "spec", "equipment info")

		case startsWithLabel(lower, "type"):
			value := strings.ToLower(clearableValue(t, "type"))
			if value == "" {
				out.Product.ProductType = services.ProductTypeGeneral
				out.Fields["product_type"] = true
			} else if services.ValidProductType(value) {
				out.Product.ProductType = value
				out.Fields["product_type"] = true
			} else {
				out.Warnings = append(out.Warnings, RowError{
					Field: "product_type", Value: value, Msg: "expected medicine, equipment or general",
				})
			}

		case startsWithLabel(lower, "notes"):
			out.Fields["notes"] = true
			out.Product.Notes = clearableValue(t, "notes")
		}
	}

	if !out.Fields["generic_name"] && out.Product.GenericName == "" {
		if inner := lastParenthetical(nameLine); inner != "" {
			if generic := genericFromParenthetical(inner); generic != "" {
				out.Product.GenericName = generic
				out.Fields["generic_name"] = true
			}
		}
	}
	if !out.Fields["strength"] && out.Product.Strength == "" {
		if strength := strengthRE.FindString(nameLine); strength != "" {
			out.Product.Strength = strings.Join(strings.Fields(strength), " ")
			out.Fields["strength"] = true
		}
	}
	if !out.Fields["dosage_form"] && out.Product.DosageForm == "" {
		if form := detectForm(nameLine); form != "" {
			out.Product.DosageForm = form
			out.Fields["dosage_form"] = true
		}
	}
	if !out.Fields["brand"] && out.Product.Brand == "" {
		if brand := leadingBrand(nameLine); brand != "" {
			out.Product.Brand = brand
			out.Fields["brand"] = true
		}
	}
	if !out.Fields["product_type"] && out.Product.ProductType == "" {
		out.Product.ProductType = inferPasteType(nameLine, out.Product)
		out.Fields["product_type"] = true
	}

	return out, nil
}

type pasteBlock struct {
	lines []string
	line  int
	raw   string
}

func normalizePasteText(text string) string {
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return text
}

func splitPasteBlocks(text string) ([]pasteBlock, []RowError, error) {
	lines := strings.Split(text, "\n")
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return nil, nil, fmt.Errorf("the message is empty")
	}
	lines = lines[start:end]

	var (
		blocks   []pasteBlock
		current  []string
		startAt  = start + 1
		warnings []RowError
	)
	flush := func() {
		if len(current) == 0 {
			return
		}
		blocks = append(blocks, pasteBlock{
			lines: current,
			line:  startAt,
			raw:   strings.Join(current, "\n"),
		})
		current = nil
	}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			j := i + 1
			for j < len(lines) && strings.TrimSpace(lines[j]) == "" {
				j++
			}
			if j >= len(lines) {
				continue
			}
			next := lines[j]
			if isNumberedStart(next) || (blockHasMetadata(current) && !isMetadataLine(next)) {
				flush()
				i = j - 1
				continue
			}
			if len(current) > 0 {
				current = append(current, line)
			}
			continue
		}

		if isNumberedStart(line) && len(current) > 0 {
			flush()
		}
		if len(current) == 0 {
			startAt = start + i + 1
		}
		current = append(current, line)
	}
	flush()

	firstNumbered := -1
	for i, b := range blocks {
		if len(b.lines) > 0 && isNumberedStart(b.lines[0]) {
			firstNumbered = i
			break
		}
	}
	if firstNumbered > 0 {
		warnings = append(warnings, RowError{
			Row: blocks[0].line,
			Msg: "ignored text before the first product",
		})
		blocks = blocks[firstNumbered:]
	}
	return blocks, warnings, nil
}

func trimBlankLines(lines []string) []string {
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[start:end]
}

func isNumberedStart(line string) bool {
	return numberedStartRE.MatchString(line)
}

func blockHasMetadata(lines []string) bool {
	for _, line := range lines {
		if isMetadataLine(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

func isMetadataLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || barePriceRE.MatchString(t) {
		return true
	}
	for _, emoji := range []string{"💰", "📦", "⏰", "📅"} {
		if strings.HasPrefix(t, emoji) {
			return true
		}
	}
	lower := strings.ToLower(t)
	for _, label := range []string{
		"price", "exp", "expiry", "ctn", "pack", "stock", "qty", "origin",
		"mfg", "manufacturer", "generic", "brand", "strength", "form", "type",
		"units per box", "units/box", "boxes per carton", "boxes/carton", "notes",
		"model", "model/spec", "spec", "equipment info",
	} {
		if startsWithLabel(lower, label) {
			return true
		}
	}
	return false
}

func startsWithLabel(lower, label string) bool {
	return lower == label ||
		strings.HasPrefix(lower, label+":") ||
		strings.HasPrefix(lower, label+" ")
}

func isPriceLine(line string) bool {
	lower := strings.ToLower(line)
	return barePriceRE.MatchString(line) || strings.Contains(line, "💰") ||
		startsWithLabel(lower, "price") || strings.Contains(lower, "etb") ||
		strings.Contains(lower, "birr")
}

func isExpiryLine(line string) bool {
	lower := strings.ToLower(line)
	return strings.ContainsAny(line, "⏰📅") || startsWithLabel(lower, "exp") ||
		startsWithLabel(lower, "expiry")
}

func isPackLine(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(line, "📦") || startsWithLabel(lower, "ctn") ||
		startsWithLabel(lower, "pack")
}

func stripEmoji(v string) string {
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(v), "💰📦⏰📅"))
}

func isClearValue(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "-", "—", "clear", "none", "n/a":
		return true
	}
	return false
}

func clearableValue(v string, labels ...string) string {
	value := stripLabelValue(v, labels...)
	if isClearValue(value) {
		return ""
	}
	return value
}

func stripLabelValue(v string, labels ...string) string {
	v = strings.TrimSpace(v)
	lower := strings.ToLower(v)
	for _, label := range labels {
		if !startsWithLabel(lower, label) {
			continue
		}
		rest := strings.TrimSpace(v[len(label):])
		rest = strings.TrimSpace(strings.TrimLeft(rest, ":=-"))
		if rest != "" {
			return rest
		}
	}
	return v
}

func parsePastedPrice(line string) (float64, error) {
	match := numberRE.FindString(line)
	if match == "" {
		return 0, fmt.Errorf("could not find a price")
	}
	price, err := strconv.ParseFloat(strings.ReplaceAll(match, ",", ""), 64)
	if err != nil {
		return 0, fmt.Errorf("not a number")
	}
	if price < 0 {
		return 0, fmt.Errorf("must not be negative")
	}
	return price, nil
}

func parseOptionalInt(current int, value, field string, warnings []RowError) (int, []RowError) {
	value = strings.TrimSpace(value)
	if value == "" {
		return current, append(warnings, RowError{Field: field, Msg: "missing whole number"})
	}
	n, err := strconv.Atoi(strings.ReplaceAll(value, ",", ""))
	if err != nil {
		return current, append(warnings, RowError{Field: field, Value: value, Msg: "not a whole number"})
	}
	if n < 0 {
		return current, append(warnings, RowError{Field: field, Value: value, Msg: "must not be negative"})
	}
	return n, warnings
}

func lastParenthetical(s string) string {
	end := strings.LastIndex(s, ")")
	if end < 0 {
		return ""
	}
	start := strings.LastIndex(s[:end], "(")
	if start < 0 {
		return ""
	}
	return strings.TrimSpace(s[start+1 : end])
}

func genericFromParenthetical(inner string) string {
	generic := strengthRE.ReplaceAllString(inner, " ")
	generic = formRE.ReplaceAllString(generic, " ")
	generic = oralRE.ReplaceAllString(generic, " ")
	generic = strings.Join(strings.Fields(generic), " ")
	generic = strings.Trim(generic, " -,:;()[]")
	return generic
}

func detectForm(s string) string {
	match := formRE.FindString(s)
	if match == "" {
		return ""
	}
	return normalizeForm(match)
}

func normalizeForm(v string) string {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(v), ".,;:()[]")) {
	case "tablet", "tablets", "tab", "tabs":
		return "tablet"
	case "capsule", "capsules", "cap", "caps":
		return "capsule"
	case "syrup", "syrups":
		return "syrup"
	case "suspension", "suspensions", "susp":
		return "suspension"
	case "injection", "injections", "inj":
		return "injection"
	case "ointment", "ointments":
		return "ointment"
	case "cream", "creams":
		return "cream"
	case "drop", "drops":
		return "drops"
	case "inhaler", "inhalers":
		return "inhaler"
	case "other":
		return "other"
	}
	return ""
}

func leadingBrand(name string) string {
	for _, field := range strings.Fields(name) {
		token := strings.Trim(field, "()[],:;")
		if token == "" || strengthRE.MatchString(token) || detectForm(token) != "" {
			continue
		}
		return token
	}
	return ""
}

func inferPasteType(name string, m services.Medicine) string {
	lower := strings.ToLower(name)
	equipment := strings.TrimSpace(m.EquipmentInfo) != "" || containsAny(lower,
		"equipment", "device", "machine", "instrument", "monitor", "kit",
		"thermometer", "nebulizer", "oxygen", "wheelchair", "stethoscope")
	medicine := m.DosageForm != "" || m.Strength != "" || m.GenericName != "" ||
		m.ExpiryDate != nil || containsAny(lower,
		"capsule", "tablet", "syrup", "suspension", "injection")

	if medicine && (m.DosageForm != "" || m.Strength != "") {
		return services.ProductTypeMedicine
	}
	if equipment {
		return services.ProductTypeEquipment
	}
	if medicine {
		return services.ProductTypeMedicine
	}
	return services.ProductTypeGeneral
}

func containsAny(s string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}
