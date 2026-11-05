package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
)

func TestStartProductPasteSetsPasteState(t *testing.T) {
	h, manager := newWizardTestHandler(t, fsm.StateProductRawEdit, map[string]string{}, 0)
	c := &wizardTestContext{}
	comp := &services.Company{ID: "company-id", Name: "Adulis"}

	if err := h.startProductPaste(c, comp); err != nil {
		t.Fatal(err)
	}

	state, err := manager.GetState(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil || state.State != fsm.StateProductPaste {
		t.Fatalf("state = %+v, want product paste", state)
	}
	if state.Data["company_id"] != comp.ID || state.Data["org_short"] != services.ShortID(comp.ID) {
		t.Errorf("paste data = %+v", state.Data)
	}
	if state.Step != 0 {
		t.Errorf("step = %d, want 0", state.Step)
	}
	if got := lastSent(c); !strings.Contains(got, "Paste products for Adulis") {
		t.Errorf("prompt = %q", got)
	}
}

func TestHandleProductPasteTextReasksOnEmptyMessage(t *testing.T) {
	data := map[string]string{"company_id": "company-id", "org_short": "short"}
	h, manager := newWizardTestHandler(t, fsm.StateProductPaste, data, 0)
	c := &wizardTestContext{text: "   "}

	if err := h.HandleProductPasteText(c); err != nil {
		t.Fatal(err)
	}

	if got := lastSent(c); !strings.Contains(got, "Send the blocks again") {
		t.Errorf("retry prompt = %q", got)
	}
	state, err := manager.GetState(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil || state.State != fsm.StateProductPaste {
		t.Fatalf("state = %+v, want product paste", state)
	}
	if state.Data["company_id"] != "company-id" || state.Data["org_short"] != "short" {
		t.Errorf("paste data changed: %+v", state.Data)
	}
}
