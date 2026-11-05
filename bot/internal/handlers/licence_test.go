package handlers

import (
	"testing"
	"time"
)

func TestFormatLicenceDate(t *testing.T) {
	if got := formatLicenceDate(nil); got != "not set" {
		t.Errorf("nil date = %q, want not set", got)
	}
	zero := time.Time{}
	if got := formatLicenceDate(&zero); got != "not set" {
		t.Errorf("zero date = %q, want not set", got)
	}
	date := time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC)
	if got := formatLicenceDate(&date); got != "04 Mar 2026" {
		t.Errorf("date = %q, want 04 Mar 2026", got)
	}
}
