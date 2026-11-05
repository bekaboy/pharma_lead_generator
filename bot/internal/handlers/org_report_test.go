package handlers

import (
	"strings"
	"testing"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestOrgReportTextIncludesAllTimeSections(t *testing.T) {
	expires := time.Date(2027, time.March, 31, 0, 0, 0, 0, time.UTC)
	r := &services.OrgReport{
		CompanyName:       "Adulis Pharma",
		OrgType:           services.OrgTypeDistributor,
		Status:            "active",
		Location:          "Addis Ababa",
		Phone:             "+251900000000",
		TINNumber:         "123456",
		LicenseNumber:     "LIC-1",
		LicenseExpiresAt:  &expires,
		ProfileComplete:   true,
		GeneratedAt:       time.Date(2026, time.October, 25, 12, 0, 0, 0, time.UTC),
		ContactsTotal:     10,
		ContactsOptedIn:   8,
		TelegramReachable: 6,
		TelegramOptedIn:   4,
		ConsentWithdrawn:  2,
		Leads:             3,
		Replies:           2,
		ChannelPosts:      4,
		LicenceDocuments:  1,
		ProductsTotal:     7,
		Medicines:         5,
		Equipment:         1,
		General:           1,
		Draft:             2,
		Submitted:         1,
		Approved:          3,
		Rejected:          1,
		WithPrice:         5,
		WithoutPrice:      2,
		InStock:           4,
		OutOfStock:        3,
		WithImage:         6,
		MissingImage:      1,
		Expired:           1,
		Expiring30:        2,
		Expiring90:        1,
		TopCategories:     []services.CategoryCount{{Name: "Analgesics", Count: 4}},
	}
	text := orgReportText(r)
	for _, want := range []string{
		"Adulis Pharma", "All time", "25 Oct 2026",
		"Contacts", "Total: 10", "Telegram opted in: 4",
		"Leads: 3", "Channel posts: 4",
		"Products: 7", "medicines: 5", "draft 2",
		"Missing price: 2", "Expiring within 30 days: 2",
		"Analgesics — 4", "Review 2 product(s) with no price",
		"Licence expires: 31 Mar 2027",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("report text is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Revenue is not available") {
		t.Errorf("report text still contains the revenue note:\n%s", text)
	}
}

func TestOrgReportMarkupHasCSVAndProductButtons(t *testing.T) {
	markup := orgReportMarkup("abc123def456")
	want := map[string]bool{
		"rep:csv:abc123def456":  false,
		"rep:prod:abc123def456": false,
		"rep:orgs:0":            false,
		dashHome:                false,
	}
	for _, row := range markup.InlineKeyboard {
		for _, button := range row {
			if _, ok := want[button.Data]; ok {
				want[button.Data] = true
			}
		}
	}
	for data, present := range want {
		if !present {
			t.Errorf("report markup is missing a button for %q", data)
		}
	}
}

func TestReportShortIDAcceptsLegacyRangeSuffix(t *testing.T) {
	for payload, want := range map[string]string{
		"abc123":     "abc123",
		"abc123:7":   "abc123",
		"abc123:30":  "abc123",
		"abc123:all": "abc123",
		"":           "",
		"  abc123  ": "abc123",
	} {
		if got := reportShortID(payload); got != want {
			t.Errorf("reportShortID(%q) = %q, want %q", payload, got, want)
		}
	}
}
