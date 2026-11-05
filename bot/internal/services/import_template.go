package services

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

// templateColumn is one column of a downloadable import template.
type TemplateColumn struct {
	// Name is the header exactly as the importer expects it, including case.
	Name string
	// Note becomes a comment row and a cell comment in the workbook, so the
	// operator learns the format from the file instead of from the bot.
	Note string
}

// ProductTemplateColumns is the canonical product import header.
//
// It must stay in step with the importer: looksLikeHeader keys off a subset of
// these names to tell a product file from a contact file, so a rename here that
// is not made there turns a correct upload into a rejected one.
var ProductTemplateColumns = []TemplateColumn{
	{Name: "number", Note: "Row number. Ignored on import; it is there so you can keep your place"},
	{Name: "name", Note: "Optional display name. Blank builds the name from generic_name or equipment_name"},
	{Name: "product_type", Note: "medicine, equipment or general. Blank is inferred"},
	{Name: "generic_name", Note: "Medicine name, e.g. Paracetamol. Leave empty for equipment"},
	{Name: "equipment_name", Note: "Device name, e.g. Digital thermometer. Leave empty for medicines"},
	{Name: "brand", Note: "Brand name shown to customers"},
	{Name: "category", Note: "Free text, e.g. Analgesics"},
	{Name: "unit", Note: "e.g. box, vial, carton"},
	{Name: "dosage_form", Note: "One of: tablet, capsule, syrup, suspension, injection, ointment, cream, drops, inhaler, other"},
	{Name: "strength", Note: "e.g. 500mg, 125mg/5ml"},
	{Name: "equipment_info", Note: "Model, specification or usage note for equipment"},
	{Name: "manufacturer", Note: "Maker name"},
	{Name: "pack_size", Note: "e.g. 24 tablets"},
	{Name: "rx_required", Note: "true/false, yes/no, or 1/0"},
	{Name: "expiry", Note: "YYYY-MM-DD"},
	{Name: "manufactured_country", Note: "Country where the product was made"},
	{Name: "price", Note: "Unit price in ETB, numbers only"},
	{Name: "bulk_price", Note: "Bulk price in ETB, numbers only"},
	{Name: "bulk_min_qty", Note: "Minimum quantity for the bulk price"},
	{Name: "units_per_box", Note: "How many units are in one box"},
	{Name: "boxes_per_carton", Note: "How many boxes are in one carton"},
	{Name: "stock", Note: "Units currently in stock, a whole number"},
	{Name: "notes", Note: "Free text"},
}

// ContactTemplateColumns is the canonical contact import header.
var ContactTemplateColumns = []TemplateColumn{
	{Name: "phone_number", Note: "REQUIRED. With country code, e.g. +251911234567"},
	{Name: "name", Note: "Contact name"},
	{Name: "company_name", Note: "Their organisation"},
	{Name: "region", Note: "e.g. Addis Ababa"},
	{Name: "tags", Note: "Semicolon separated, e.g. pharmacy;wholesale"},
	{Name: "tier", Note: "e.g. A, B"},
}

// ProductTemplateExamples are illustrative rows. They are written so the importer
// accepts them unchanged, which lets the operator fill the file in and upload it
// as a working smoke test before touching real data.
var ProductTemplateExamples = [][]string{
	{
		"1", "Paracetamol 500mg", "medicine", "Paracetamol", "", "Panadol",
		"Analgesics", "tablet", "tablet", "500mg", "", "GSK", "10x10",
		"false", "2027-06-30", "India", "12.50", "110.00", "20", "20", "10",
		"300", "Keep dry",
	},
	{
		"2", "Digital thermometer", "equipment", "", "Digital thermometer", "AccuMed",
		"Diagnostics", "unit", "", "", "Non-contact infrared", "AccuMed", "1",
		"false", "2029-12-31", "China", "850.00", "780.00", "10", "1", "20",
		"5", "Includes probe",
	},
}

// ContactTemplateExamples are illustrative rows, likewise.
var ContactTemplateExamples = [][]string{
	{"+251911000001", "Selam Bekele", "Sunrise Pharmacy", "Addis Ababa", "pharmacy", "A"},
	{"+251911000002", "Dawit Alemayehu", "Mesfin Medical", "Addis Ababa", "hospital", "B"},
}

// TemplateFormat names a downloadable template encoding.
type TemplateFormat string

const (
	FormatCSV  TemplateFormat = "csv"
	FormatXLSX TemplateFormat = "xlsx"
)

// ProductTemplate renders the product import template in the requested format.
func ProductTemplate(format TemplateFormat) ([]byte, string, error) {
	return renderTemplate(format, "products-template", ProductTemplateColumns, ProductTemplateExamples)
}

// ContactTemplate renders the contact import template in the requested format.
func ContactTemplate(format TemplateFormat) ([]byte, string, error) {
	return renderTemplate(format, "contacts-template", ContactTemplateColumns, ContactTemplateExamples)
}

func renderTemplate(format TemplateFormat, base string, cols []TemplateColumn, examples [][]string) ([]byte, string, error) {
	switch format {
	case FormatCSV:
		data, err := renderCSV(cols, examples)
		return data, base + ".csv", err
	case FormatXLSX:
		data, err := renderXLSX(cols, examples)
		return data, base + ".xlsx", err
	default:
		return nil, "", fmt.Errorf("unsupported template format %q", format)
	}
}

// renderCSV writes the header and the example rows, and nothing else.
//
// An explanatory row directly beneath the header is tempting and wrong: the
// importer reads every row after the header as data, so a row of instructions
// is parsed as a price, a phone number and a date, and every one of them is
// rejected. The operator who filled the file in as instructed would still be
// unable to import it. The column reference lives in the chat instead, via
// /import/template and the template-help button.
func renderCSV(cols []TemplateColumn, examples [][]string) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	header := make([]string, len(cols))
	for i, c := range cols {
		header[i] = c.Name
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}
	for _, row := range examples {
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// renderXLSX builds the workbook with a header row and the examples, and puts
// the column reference on a second sheet.
//
// The reference cannot sit under the header for the same reason it cannot in
// CSV: a workbook is converted to CSV on upload, so a notes row would become a
// rejected data row. A separate sheet keeps the guidance visible without
// putting it where the parser can see it.
func renderXLSX(cols []TemplateColumn, examples [][]string) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()
	const sheet = "Template"
	const howSheet = "How to use"

	// The first sheet is the data, because ReadSpreadsheet reads sheets[0]: a
	// workbook whose instructions came first would be read as the catalogue.
	index, err := f.NewSheet(sheet)
	if err != nil {
		return nil, err
	}
	if _, err := f.NewSheet(howSheet); err != nil {
		return nil, err
	}
	f.SetActiveSheet(index)

	headerStyle, err := f.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true, Color: "FFFFFF"},
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"2C3E50"}},
		Alignment: &excelize.Alignment{Horizontal: "left", Vertical: "center"},
	})
	if err != nil {
		return nil, err
	}
	noteStyle, err := f.NewStyle(&excelize.Style{
		Alignment: &excelize.Alignment{WrapText: true, Vertical: "top"},
		Font:      &excelize.Font{Italic: true, Color: "808080"},
	})
	if err != nil {
		return nil, err
	}

	// excelize columns are lettered from 1.
	for i, c := range cols {
		col, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			return nil, err
		}
		cell := col + "1"
		if err := f.SetCellStr(sheet, cell, c.Name); err != nil {
			return nil, err
		}
		f.SetCellStyle(sheet, cell, cell, headerStyle)
		f.SetColWidth(sheet, col, col, float64(max(18, min(34, len(c.Name)+6))))

		// The column reference, on its own sheet.
		if err := f.SetCellStr(howSheet, col+"1", c.Name); err != nil {
			return nil, err
		}
		if err := f.SetCellStr(howSheet, col+"2", c.Note); err != nil {
			return nil, err
		}
	}
	f.SetColWidth(howSheet, "A", "A", 20)
	f.SetColWidth(howSheet, "B", "B", 70)
	f.SetCellStyle(howSheet, "A1", "B1", headerStyle)
	f.SetCellStyle(howSheet, "A2", "B2", noteStyle)
	if err := f.SetCellStr(howSheet, "A4", "Delete the example rows before importing."); err != nil {
		return nil, err
	}

	for r, row := range examples {
		for i, value := range row {
			col, err := excelize.ColumnNumberToName(i + 1)
			if err != nil {
				return nil, err
			}
			if err := f.SetCellStr(sheet, fmt.Sprintf("%s%d", col, r+3), value); err != nil {
				return nil, err
			}
		}
	}

	f.DeleteSheet("Sheet1")

	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// TemplateColumnNames returns just the headers, for help text and for tests
// that assert the template and the importer agree.
func TemplateColumnNames(cols []TemplateColumn) []string {
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		out = append(out, c.Name)
	}
	return out
}

// ImportColumnHelp renders the column list for the /import help text, so the
// help can never advertise a column the importer would reject.
func ImportColumnHelp(cols []TemplateColumn) string {
	return strings.Join(TemplateColumnNames(cols), ", ")
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
