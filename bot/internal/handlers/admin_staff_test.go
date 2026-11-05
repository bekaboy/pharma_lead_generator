package handlers

import (
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestStaffRoleValid(t *testing.T) {
	for _, role := range []string{"admin", "operator", "viewer"} {
		if !staffRoleValid(role) {
			t.Errorf("%q should be valid", role)
		}
	}
	for _, role := range []string{"", "owner", "ADMIN"} {
		if staffRoleValid(role) {
			t.Errorf("%q should be invalid", role)
		}
	}
}

func TestLastAdminBlocked(t *testing.T) {
	staff := []services.Staff{
		{TelegramID: 1, Role: "admin"},
		{TelegramID: 2, Role: "operator"},
	}
	if !lastAdminBlocked(staff, 1, "") {
		t.Error("removing the only admin should be blocked")
	}
	if !lastAdminBlocked(staff, 1, "viewer") {
		t.Error("demoting the only admin should be blocked")
	}
	if lastAdminBlocked(staff, 1, "admin") {
		t.Error("keeping the only admin as admin should be allowed")
	}
	if lastAdminBlocked(staff, 2, "") {
		t.Error("removing a non-admin should be allowed")
	}

	staff = append(staff, services.Staff{TelegramID: 3, Role: "admin"})
	if lastAdminBlocked(staff, 1, "viewer") {
		t.Error("demoting one of two admins should be allowed")
	}
	if lastAdminBlocked(staff, 1, "") {
		t.Error("removing one of two admins should be allowed")
	}
}

func TestParseStaffCallbackID(t *testing.T) {
	id, ok := parseStaffCallbackID("staff:view:123", "staff:view:")
	if !ok || id != 123 {
		t.Fatalf("got %d, %v", id, ok)
	}
	for _, data := range []string{"staff:view:", "staff:view:abc", "staff:view:12x"} {
		if _, ok := parseStaffCallbackID(data, "staff:view:"); ok {
			t.Errorf("%q should not parse", data)
		}
	}
}

func TestStaffLabelFallsBackAndTruncates(t *testing.T) {
	if got := staffLabel(services.Staff{TelegramID: 42}); got != "Telegram 42" {
		t.Errorf("got %q", got)
	}
	got := staffLabel(services.Staff{Name: strings.Repeat("a", 80)})
	if len([]rune(got)) != 48 {
		t.Errorf("label length = %d, want 48", len([]rune(got)))
	}
}
