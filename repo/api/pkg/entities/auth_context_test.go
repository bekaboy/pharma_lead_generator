package entities

import "testing"

func TestAuthContextIsNoop(t *testing.T) {
	if !(AuthContext{}).IsNoop() {
		t.Fatal("empty auth context should be a noop")
	}

	if (AuthContext{ID: "system-user-id"}).IsNoop() {
		t.Fatal("auth context with an ID should not be a noop")
	}
}
