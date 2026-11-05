package services

import (
	"fmt"
	"strings"
	"time"
)

// Coercion helpers for values decoded from a staged import payload.
//
// The payload has made a round trip through JSON, so a price is a float64, a
// stock count a float64 that should be an int, and a date a string. These make
// the conversion explicit and total: a value that cannot be read becomes the zero
// value rather than an error, because a single unreadable cell must not abort
// four hundred good rows.

func stringOf(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func rawStringOf(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func floatOf(v any) float64 {
	if f, ok := toFloat(v); ok {
		return f
	}
	return 0
}

func intOf(v any) int {
	return int(floatOf(v))
}

func boolOf(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "true", "yes", "y", "1", "on":
			return true
		}
	}
	return false
}

// dateOf converts a staged date to a *time.Time the database accepts, or nil for
// an absent or empty one. An unparseable date is nil rather than the zero time:
// 0001-01-01 is a real date and would be stored as a genuine expiry.
func dateOf(v any) *time.Time {
	s := stringOf(v)
	if s == "" {
		return nil
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339, "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	return nil
}

// tagsOf converts a staged tag list to the array the database stores. A
// spreadsheet cell holds one string where the column holds an array, so a
// delimited string is split.
func tagsOf(v any) []string {
	switch t := v.(type) {
	case nil:
		return []string{}
	case []string:
		out := make([]string, 0, len(t))
		for _, s := range t {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := strings.TrimSpace(stringOf(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		parts := strings.FieldsFunc(t, func(r rune) bool {
			return r == ';' || r == ',' || r == '|'
		})
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	default:
		return []string{}
	}
}
