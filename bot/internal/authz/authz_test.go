package authz

import (
	"context"
	"testing"
)

// An unconfigured admin allowlist must deny everyone. Defaulting to open would
// expose every organisation's data and every admin command.
func TestBootstrapAdminFailsClosed(t *testing.T) {
	a := New(nil, nil)

	if a.bootstrapAdmins[123] {
		t.Fatal("no admin may be authorised when ADMIN_TELEGRAM_IDS is unset")
	}
	if len(a.bootstrapAdmins) != 0 {
		t.Fatalf("expected an empty allowlist, got %v", a.bootstrapAdmins)
	}
	if a.IsAdmin(context.Background(), 123) {
		t.Fatal("IsAdmin must be false without configuration")
	}
}

func TestBootstrapAdminAllowsConfiguredID(t *testing.T) {
	a := New(nil, []int64{111, 222})

	for _, id := range []int64{111, 222} {
		if !a.bootstrapAdmins[id] {
			t.Errorf("ID %d should be allowed", id)
		}
	}
	if a.bootstrapAdmins[333] {
		t.Error("an unlisted ID must not be allowed")
	}
}

// Staff-table roles must outrank nothing but the admin role, and revocation
// must take effect as soon as the table is refreshed.
func TestStaffRolesAndRevocation(t *testing.T) {
	a := New(nil, nil)

	a.staff = map[int64]Membership{
		10: {WorkspaceID: "ws-1", Role: RoleAdmin},
		20: {WorkspaceID: "ws-1", Role: RoleOperator},
		30: {WorkspaceID: "ws-1", Role: RoleViewer},
		40: {WorkspaceID: "ws-1", Role: Role("disabled")},
	}

	if got := a.RoleFor(nil, 10); got != RoleAdmin {
		t.Errorf("ID 10 role = %s, want admin", got)
	}
	if got := a.RoleFor(nil, 20); got != RoleOperator {
		t.Errorf("ID 20 role = %s, want operator", got)
	}
	if got := a.RoleFor(nil, 30); got != RoleViewer {
		t.Errorf("ID 30 role = %s, want viewer", got)
	}
	// A disabled role must not grant admin.
	if a.IsAdmin(context.Background(), 40) {
		t.Error("a disabled staff entry must not grant admin")
	}

	// Revoke the admin.
	delete(a.staff, 10)
	if a.IsAdmin(context.Background(), 10) {
		t.Error("removing an admin from the map must revoke access")
	}
}

func TestRoleOrdering(t *testing.T) {
	cases := []struct {
		have, want Role
		ok         bool
	}{
		{RoleAdmin, RoleViewer, true},
		{RoleAdmin, RoleAdmin, true},
		{RoleOperator, RoleOperator, true},
		{RoleOperator, RoleAdmin, false},
		{RoleCompanyOwner, RoleOperator, false},
		{RoleCompanyOwner, RoleViewer, true},
		{RoleNone, RoleViewer, false},
		{RoleNone, RoleAdmin, false},
	}
	for _, tc := range cases {
		if got := tc.have.atLeast(tc.want); got != tc.ok {
			t.Errorf("%s.atLeast(%s) = %v, want %v", tc.have, tc.want, got, tc.ok)
		}
	}
}

func TestParseIDList(t *testing.T) {
	cases := []struct {
		in   string
		want []int64
	}{
		{"", nil},
		{"  ", nil},
		{"111", []int64{111}},
		{"111,222", []int64{111, 222}},
		{" 111 , 222 ,, 333 ", []int64{111, 222, 333}},
		{"0", nil},                         // 0 is not a real Telegram id
		{"abc", nil},                       // junk ignored
		{"111,abc,222", []int64{111, 222}}, // junk between good values
	}
	for _, tc := range cases {
		got := ParseIDList(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("ParseIDList(%q) = %v, want %v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("ParseIDList(%q) = %v, want %v", tc.in, got, tc.want)
				break
			}
		}
	}
}
