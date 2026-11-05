package services

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ParseDate accepts the handful of date shapes an operator actually types and
// normalises them to a date. The wizard prompts for YYYY-MM-DD, but a date
// arriving from a spreadsheet, a licence PDF or a chat message is just as likely
// to be 15/01/2025 or 15-Jan-2025, and rejecting those would make the import
// path and the wizard disagree about what a date is.
func ParseDate(raw string) (time.Time, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return time.Time{}, fmt.Errorf("date is empty")
	}

	layouts := []string{
		"2006-01-02",
		"2006/01/02",
		"02/01/2006",
		"02-01-2006",
		"02.01.2006",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02 15:04:05",
		"2 Jan 2006",
		"2 January 2006",
		"Jan 2, 2006",
		"January 2, 2006",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, v); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date; use YYYY-MM-DD", raw)
}

func ParseExpiry(raw string) (time.Time, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return time.Time{}, fmt.Errorf("expiry is empty")
	}
	v = strings.TrimSpace(strings.TrimLeft(v, "⏰📅"))
	lower := strings.ToLower(v)
	for _, label := range []string{"expiry:", "exp:"} {
		if strings.HasPrefix(lower, label) {
			v = strings.TrimSpace(v[len(label):])
			break
		}
	}
	if v == "" {
		return time.Time{}, fmt.Errorf("expiry is empty")
	}

	parts := splitExpiryRange(v)
	var earliest time.Time
	for _, part := range parts {
		t, err := parseExpiryPart(part)
		if err != nil {
			return time.Time{}, err
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	return earliest, nil
}

func splitExpiryRange(v string) []string {
	replacer := strings.NewReplacer("–", "|", "—", "|", " to ", "|", " until ", "|", " - ", "|")
	v = replacer.Replace(v)
	parts := strings.Split(v, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{v}
	}
	return out
}

func parseExpiryPart(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t, nil
	}
	for _, layout := range []string{"01/2006", "1/2006", "2006-01", "2006/01", "01-2006", "1-2006"} {
		if t, err := time.Parse(layout, v); err == nil {
			return endOfMonth(t.Year(), t.Month()), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not an expiry; use MM/YYYY", v)
}

func endOfMonth(year int, month time.Month) time.Time {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC)
}

// FormatDatePtr renders an optional date for display, returning "" for nil so
// callers can treat "absent" and "empty" identically.
func FormatDatePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

// MarkCompanyProfileComplete flags an organisation as having been through the
// guided setup.
//
// It is recorded rather than inferred from the columns, because "the operator
// said they were done" and "every optional column happens to be filled" are
// different claims: a distributor legitimately has no website, and a wizard
// that refused to complete without one would just be skipped every time.
func (c *SupabaseClient) MarkCompanyProfileComplete(ctx context.Context, workspaceID, companyID string, byAdmin int64) error {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return fmt.Errorf("no workspace: refusing to update an organisation outside a tenant")
	}
	// No updated_at: the companies table belongs to the httpSMS API, whose GORM
	// model has never had that column, and the bot's migration used CREATE TABLE
	// IF NOT EXISTS so it never added one either. created_at is the only
	// timestamp this table has.
	_, err := c.pool.Exec(ctx, `
		UPDATE companies SET profile_complete = true
		 WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL
	`, companyID, workspaceID)
	if err != nil {
		return err
	}
	c.audit(ctx, byAdmin, "company.profile_complete", "companies", companyID, nil)
	return nil
}

// PriceText renders a price for display, or "" when unset so an empty column is
// not reported as a free product.
func PriceText(price float64) string {
	if price <= 0 {
		return ""
	}
	return strconv.FormatFloat(price, 'f', 2, 64) + " ETB"
}

// StockText renders a stock count, or "" when unset.
func StockText(qty int) string {
	if qty <= 0 {
		return ""
	}
	return fmt.Sprintf("%d in stock", qty)
}
