package services

import (
	"fmt"
	"strconv"
	"strings"
)

// Pagination bounds. The catalogue is browsed entirely through inline keyboard
// buttons, so a page has to fit on one Telegram message alongside its keyboard;
// eight rows is about the most that stays usable on a phone.
const (
	DefaultPageSize = 8
	MaxPageSize     = 50
)

// NormalizePage clamps caller-supplied paging into a safe range.
//
// Every paged query funnels its offset and limit through this. Without it a
// handler that parses a page number out of user input can request LIMIT 0 (which
// returns one arbitrary row while claiming a full page) or an unbounded limit,
// which is how /orgs became a table scan of the entire catalogue.
func NormalizePage(offset, limit int) (int, int) {
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	if offset < 0 {
		offset = 0
	}
	return offset, limit
}

// Page is one page of a larger result set, plus the total needed to render
// navigation. Total is counted by the same query rather than inferred from the
// page length, so the last page is knowable.
type Page[T any] struct {
	Items  []T
	Total  int
	Offset int
	Limit  int
}

// NewPage builds a page from a query result, normalising the bounds so the
// navigation helpers below can never divide by zero or report a page beyond the
// last one.
func NewPage[T any](items []T, total, offset, limit int) Page[T] {
	offset, limit = NormalizePage(offset, limit)
	if items == nil {
		items = []T{}
	}
	return Page[T]{Items: items, Total: total, Offset: offset, Limit: limit}
}

// HasPrev reports whether there is a page before this one.
func (p Page[T]) HasPrev() bool { return p.Offset > 0 }

// HasNext reports whether there is a page after this one.
func (p Page[T]) HasNext() bool { return p.Offset+p.Limit < p.Total }

// Number is the 1-based page index, for display.
//
// Guards a zero limit: NewPage normalises it away, but these helpers are
// exported and a Page built by hand elsewhere would otherwise divide by zero
// and take the handler goroutine with it.
func (p Page[T]) Number() int {
	if p.Limit <= 0 {
		return 1
	}
	return p.Offset/p.Limit + 1
}

// Count is the total number of pages, for display.
func (p Page[T]) Count() int {
	if p.Limit <= 0 {
		return 1
	}
	pages := p.Total / p.Limit
	if p.Total%p.Limit != 0 {
		pages++
	}
	if pages < 1 {
		return 1
	}
	return pages
}

// PrevOffset is the offset of the preceding page, clamped to the first page.
func (p Page[T]) PrevOffset() int {
	if !p.HasPrev() {
		return 0
	}
	return max(0, p.Offset-p.Limit)
}

// NextOffset is the offset of the following page, clamped so an operator
// holding the last button cannot walk past the end and land on an empty page.
func (p Page[T]) NextOffset() int {
	if !p.HasNext() {
		return p.Offset
	}
	return p.Offset + p.Limit
}

// Empty reports whether this page has no rows.
func (p Page[T]) Empty() bool { return len(p.Items) == 0 }

// Range is the human "showing 1-8 of 250" line.
func (p Page[T]) Range() string {
	if p.Total == 0 {
		return "none"
	}
	first := p.Offset + 1
	last := p.Offset + len(p.Items)
	if last > p.Total {
		last = p.Total
	}
	return fmt.Sprintf("%d-%d of %d", first, last, p.Total)
}

// Paging is the parsed form of a "/cmd page 3" argument. Page is 1-based because
// that is what a human types; Offset is what the query layer wants.
type Paging struct {
	Page   int
	Offset int
	Limit  int
}

// ParsePaging reads an optional page number from the arguments of a command.
// A missing, non-numeric or out-of-range argument yields page 1 rather than an
// error, so a mistyped page number navigates to the start instead of showing an
// error to the operator.
func ParsePaging(args []string) Paging {
	return ParsePagingWithLimit(args, DefaultPageSize)
}

// ParsePagingWithLimit is ParsePaging with an explicit page size.
func ParsePagingWithLimit(args []string, limit int) Paging {
	_, limit = NormalizePage(0, limit)

	page := 1
	if len(args) > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(args[0])); err == nil && n > 0 {
			page = n
		}
	}
	return Paging{Page: page, Offset: (page - 1) * limit, Limit: limit}
}

// ===================== Short IDs =====================

// ShortID renders a uuid as the 12-character form used in callback_data.
//
// Migration 008 defines this as a stored generated column over
// left(replace(id::text,'-',”), 12), which Postgres renders in lower case, so
// the result must be lower case too or a lookup finds nothing. Normalizing
// through NormalizeShortID also strips hyphens and padding, so a uuid copied out
// of any admin view resolves.
func ShortID(id string) string {
	cleaned := NormalizeShortID(id)
	if len(cleaned) <= ShortIDLength {
		return cleaned
	}
	return cleaned[:ShortIDLength]
}

// ShortIDLength is the number of hex characters in a short id. It matches the
// generated column in migration 008.
const ShortIDLength = 12

// NormalizeShortID accepts whatever an operator typed and canonicalises it:
// trimmed, lower-cased, hyphens and spaces stripped, "0x" removed. This lets
// "/org 32662C0A", "/org 3266 2c0a" and "/org 32662c0a-6923..." all resolve to
// the same organisation without the handler needing to know the full form.
func NormalizeShortID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	s = strings.TrimPrefix(s, "0x")
	return s
}

// ValidateShortID reports whether raw is shaped like a short id. It is used to
// reject obvious rubbish before it reaches a query, not as a security boundary
// -- the lookup is a parameterised equality against the short_id column.
func ValidateShortID(raw string) error {
	s := NormalizeShortID(raw)
	if s == "" {
		return fmt.Errorf("id is required")
	}
	if len(s) != ShortIDLength {
		return fmt.Errorf("id must be %d characters, got %d", ShortIDLength, len(s))
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return fmt.Errorf("id must be hexadecimal, got %q", string(r))
		}
	}
	return nil
}

// Catalogue load bounds.
//
// A catalogue browse is paged, so a handler asking for products should be
// reading a page. The renderer, which genuinely needs the whole set, asks
// explicitly for the maximum rather than receiving it implicitly.
const (
	DefaultCatalogueLoad = 200
	MaxCatalogueLoad     = 20000
)
