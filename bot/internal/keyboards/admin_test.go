package keyboards

import "testing"

func TestAdminMenuLabelsAreUnique(t *testing.T) {
	menu := AdminMenu()
	if menu == nil || len(menu.ReplyKeyboard) != 4 {
		t.Fatalf("admin menu = %+v, want four rows", menu)
	}
	seen := map[string]bool{}
	for _, row := range menu.ReplyKeyboard {
		for _, button := range row {
			if button.Text == "" {
				t.Error("admin menu has an empty label")
			}
			if seen[button.Text] {
				t.Errorf("admin menu repeats %q", button.Text)
			}
			seen[button.Text] = true
		}
	}
	if len(seen) != 7 {
		t.Errorf("admin menu has %d labels, want 7", len(seen))
	}
	for _, want := range []string{
		AdminHomeLabel, AdminOrgsLabel, AdminImportsLabel,
		AdminReportsLabel, AdminStaffLabel, AdminChannelLabel, AdminHelpLabel,
	} {
		if !seen[want] {
			t.Errorf("admin menu is missing %q", want)
		}
	}

	owner := MainMenu(true)
	for _, row := range owner.ReplyKeyboard {
		for _, button := range row {
			if seen[button.Text] {
				t.Errorf("admin and owner menus both use %q", button.Text)
			}
		}
	}
}
