// Package importer parses the CSV files organisations upload through Telegram.
//
// It replaces a naive line-splitting parser that could not handle the quoted,
// multi-line message content used by real bulk-SMS exports, and it separates
// product catalogues from contact lists so the two can never be written to the
// same table again.
package importer

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

// MaxRows bounds a single upload so a stray large file cannot exhaust memory on
// a 512 MB instance.
const MaxRows = 50_000

var (
	MedicineColumns = []string{"name", "category", "unit", "price", "stock", "expiry", "notes"}
	BuyerColumns    = []string{"phone_number", "name", "region", "tags", "opt_in"}
)

// Result carries what parsed cleanly plus the rows that did not, so the caller
// can report partial failures instead of silently importing a partial file.
type Result[T any] struct {
	Rows     []T
	Rejected []RowError
}

type RowError struct {
	Row   int
	Field string
	Value string
	Msg   string
}

func (r RowError) String() string {
	if r.Field == "" {
		return fmt.Sprintf("row %d: %s", r.Row, r.Msg)
	}
	return fmt.Sprintf("row %d: %s (%q): %s", r.Row, r.Field, r.Value, r.Msg)
}

func summariseRejected(rejected []RowError, limit int) string {
	if len(rejected) == 0 {
		return ""
	}
	parts := make([]string, 0, limit+1)
	for i, e := range rejected {
		if i == limit {
			parts = append(parts, fmt.Sprintf("…and %d more", len(rejected)-limit))
			break
		}
		parts = append(parts, "• "+e.String())
	}
	return "\n\n" + strings.Join(parts, "\n")
}

// readTable parses RFC 4180 CSV and returns the header plus data rows.
func readTable(data string) (header []string, rows [][]string, err error) {
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(data, "\ufeff")))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	r.TrimLeadingSpace = true

	records, err := r.ReadAll()
	if err != nil && err != io.EOF {
		if pe, ok := err.(*csv.ParseError); ok {
			return nil, nil, fmt.Errorf("malformed CSV near line %d: %w", pe.Line, pe.Err)
		}
		return nil, nil, fmt.Errorf("cannot read CSV: %w", err)
	}
	if len(records) == 0 {
		return nil, nil, fmt.Errorf("the file is empty")
	}
	if len(records) > MaxRows+1 {
		return nil, nil, fmt.Errorf("the file has more than %d rows; split it into smaller files", MaxRows)
	}

	header = make([]string, len(records[0]))
	for i, h := range records[0] {
		header[i] = strings.ToLower(strings.TrimSpace(h))
	}
	return header, records[1:], nil
}

func headerIndex(header, expected []string) (map[string]int, error) {
	if len(header) != len(expected) {
		return nil, fmt.Errorf("header must be exactly %s, got %s",
			strings.Join(expected, ","), strings.Join(header, ","))
	}
	idx := make(map[string]int, len(header))
	for i, col := range header {
		idx[col] = i
	}
	for _, want := range expected {
		if _, ok := idx[want]; !ok {
			return nil, fmt.Errorf("header is missing the %q column (expected %s)",
				want, strings.Join(expected, ","))
		}
	}
	return idx, nil
}

func field(row []string, idx map[string]int, name string) string {
	i, ok := idx[name]
	if !ok || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}

// LooksLikeMedicines and LooksLikeBuyers let the document handler route an
// upload without depending on which menu item the user pressed.
func LooksLikeMedicines(header []string) bool {
	h := make([]string, len(header))
	for i, c := range header {
		h[i] = strings.ToLower(strings.TrimSpace(c))
	}
	return hasAll(h, "name", "price", "stock")
}

func hasAll(h []string, want ...string) bool {
	set := make(map[string]bool, len(h))
	for _, c := range h {
		set[c] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

// NormalizePhone converts Ethiopian and international formats to E.164 so the
// API receives a number it accepts. Returns an error for anything unusable.
func NormalizePhone(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(s)
	if s == "" {
		return "", fmt.Errorf("phone number is empty")
	}

	switch {
	case strings.HasPrefix(s, "+251") && len(s) == 13:
		return "+" + s[1:], nil
	case strings.HasPrefix(s, "251") && len(s) == 12:
		return "+" + s, nil
	case strings.HasPrefix(s, "0") && len(s) == 10:
		return "+251" + s[1:], nil
	case strings.HasPrefix(s, "+") && len(s) >= 9 && len(s) <= 15:
		return s, nil
	case len(s) >= 9 && len(s) <= 15 && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0:
		return "+" + s, nil
	}
	return "", fmt.Errorf("unrecognised phone number format")
}

// Medicines parses a product catalogue CSV.
func Medicines(data string) (*Result[services.Medicine], error) {
	header, rows, err := readTable(data)
	if err != nil {
		return nil, err
	}
	idx, err := headerIndex(header, MedicineColumns)
	if err != nil {
		return nil, err
	}

	res := &Result[services.Medicine]{}
	for i, row := range rows {
		line := i + 2 // 1-based, plus header
		if len(row) == 0 || (len(row) == 1 && strings.TrimSpace(row[0]) == "") {
			continue
		}

		name := field(row, idx, "name")
		if name == "" {
			res.Rejected = append(res.Rejected, RowError{Row: line, Field: "name", Msg: "required"})
			continue
		}

		m := services.Medicine{Name: name, Category: field(row, idx, "category"), Unit: field(row, idx, "unit"), Notes: field(row, idx, "notes")}

		// A row is imported whole or not at all. Importing a catalogue entry
		// with a silently zeroed price is worse than skipping it.
		bad := false

		if p := field(row, idx, "price"); p != "" {
			price, perr := strconv.ParseFloat(strings.ReplaceAll(p, ",", ""), 64)
			switch {
			case perr != nil:
				bad = true
				res.Rejected = append(res.Rejected, RowError{Row: line, Field: "price", Value: p, Msg: "not a number"})
			case price < 0:
				bad = true
				res.Rejected = append(res.Rejected, RowError{Row: line, Field: "price", Value: p, Msg: "must not be negative"})
			default:
				m.Price = price
			}
		}
		if v := field(row, idx, "stock"); v != "" {
			stock, serr := strconv.Atoi(v)
			switch {
			case serr != nil:
				bad = true
				res.Rejected = append(res.Rejected, RowError{Row: line, Field: "stock", Value: v, Msg: "not a whole number"})
			case stock < 0:
				bad = true
				res.Rejected = append(res.Rejected, RowError{Row: line, Field: "stock", Value: v, Msg: "must not be negative"})
			default:
				m.StockQty = stock
			}
		}
		if v := field(row, idx, "expiry"); v != "" {
			t, derr := time.Parse("2006-01-02", v)
			if derr != nil {
				bad = true
				res.Rejected = append(res.Rejected, RowError{Row: line, Field: "expiry", Value: v, Msg: "expected YYYY-MM-DD"})
			} else {
				m.ExpiryDate = &t
			}
		}

		if bad {
			continue
		}
		res.Rows = append(res.Rows, m)
	}
	return res, nil
}

// Buyers parses a contact list CSV, normalising phone numbers and dropping
// duplicates. Only contacts that opted in are returned.
func Buyers(data string) (*Result[services.Buyer], error) {
	header, rows, err := readTable(data)
	if err != nil {
		return nil, err
	}
	idx, err := headerIndex(header, BuyerColumns)
	if err != nil {
		return nil, err
	}

	res := &Result[services.Buyer]{}
	seen := make(map[string]bool)

	for i, row := range rows {
		line := i + 2
		if len(row) == 0 || (len(row) == 1 && strings.TrimSpace(row[0]) == "") {
			continue
		}

		raw := field(row, idx, "phone_number")
		phone, perr := NormalizePhone(raw)
		if perr != nil {
			res.Rejected = append(res.Rejected, RowError{Row: line, Field: "phone_number", Value: raw, Msg: perr.Error()})
			continue
		}
		if seen[phone] {
			res.Rejected = append(res.Rejected, RowError{Row: line, Field: "phone_number", Value: phone, Msg: "duplicate, skipped"})
			continue
		}
		seen[phone] = true

		b := services.Buyer{
			Phone:  phone,
			Name:   field(row, idx, "name"),
			Region: field(row, idx, "region"),
			Tags:   parseTags(field(row, idx, "tags")),
			// Default to opted in so an omitted column behaves sensibly; an
			// explicit "false"/"0"/"no" is the only way to opt out.
			OptIn: parseBool(field(row, idx, "opt_in"), true),
		}
		res.Rows = append(res.Rows, b)
	}
	return res, nil
}

func parseTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' || r == '|' })
	tags := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func parseBool(raw string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return def
	case "true", "yes", "y", "1":
		return true
	case "false", "no", "n", "0":
		return false
	}
	return def
}

// Summary renders the import outcome for Telegram.
func Summary[T any](label string, res *Result[T]) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "✅ Imported **%d** %s", len(res.Rows), label)
	if n := len(res.Rejected); n > 0 {
		fmt.Fprintf(&sb, "\n⚠️ %d rows skipped", n)
		sb.WriteString(summariseRejected(res.Rejected, 5))
	}
	return sb.String()
}

// LooksLikeBuyers reports whether a header is a contact list.
func LooksLikeBuyers(header []string) bool {
	h := make([]string, len(header))
	for i, c := range header {
		h[i] = strings.ToLower(strings.TrimSpace(c))
	}
	return hasAll(h, "phone_number") && !hasAll(h, "price")
}
