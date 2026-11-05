package services

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

// Excel reading for catalogue and contact uploads.
//
// A spreadsheet is the format a distributor actually has, so supporting it is
// the difference between an import flow people use and one they retype into.
// Only the first sheet is read, and formulas are read as their cached values:
// excelize does not evaluate formulas, so a cell holding "=B2*3" arrives empty
// unless the workbook was saved by a spreadsheet application, which caches the
// result alongside the formula.

// ErrNotSpreadsheet is returned when a file is not a readable workbook.
var ErrNotSpreadsheet = errors.New("that file is not a readable .xlsx workbook")

// maxSheetRows bounds a single sheet. A workbook with a million rows would
// otherwise exhaust memory on a small instance.
const maxSheetRows = 50_000

// ReadSpreadsheet returns the first sheet of an xlsx workbook as a CSV string,
// so the existing RFC 4180 reader and parser handle both formats identically.
//
// Reading into CSV rather than parsing cells directly means one code path for
// validation, so a spreadsheet cannot be imported in a laxer way than a CSV.
func ReadSpreadsheet(data []byte) (string, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return "", errors.New("the file is empty")
	}

	file, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return "", ErrNotSpreadsheet
	}
	defer file.Close()

	sheets := file.GetSheetList()
	if len(sheets) == 0 {
		return "", ErrNotSpreadsheet
	}
	sheet := sheets[0]

	rows, err := file.GetRows(sheet, excelize.Options{RawCellValue: false})
	if err != nil {
		return "", fmt.Errorf("read sheet %q: %w", sheet, err)
	}
	if len(rows) == 0 {
		return "", errors.New("the first sheet is empty")
	}
	if len(rows) > maxSheetRows {
		return "", fmt.Errorf("the sheet has %d rows; split it into smaller files", len(rows))
	}

	var sb strings.Builder
	for i, row := range rows {
		if i > 0 {
			sb.WriteByte('\n')
		}
		for j, cell := range row {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(csvQuote(cell))
		}
	}
	return sb.String(), nil
}

// csvQuote quotes a cell for the CSV reader.
//
// Every cell is quoted unconditionally, which sidesteps the whole question of
// which cells need it: a product name containing a comma or a newline is the
// common case, not the rare one, and a cell beginning with a formula character
// would otherwise be misread.
func csvQuote(cell string) string {
	cell = strings.ReplaceAll(cell, "\x00", "")
	return `"` + strings.ReplaceAll(cell, `"`, `""`) + `"`
}

// IsSpreadsheet reports whether a filename looks like a workbook.
func IsSpreadsheet(filename string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(filename)), ".xlsx")
}
