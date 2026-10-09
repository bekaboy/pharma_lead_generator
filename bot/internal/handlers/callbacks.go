package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

type CallbackHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
}

func NewCallbackHandler(bot *tb.Bot, supabase *services.SupabaseClient, fsm *fsm.Manager) *CallbackHandler {
	return &CallbackHandler{
		bot:      bot,
		supabase: supabase,
		fsm:      fsm,
	}
}

func (h *CallbackHandler) RegisterRoutes() {
	h.bot.Handle(tb.OnCallback, h.handleCallback)
}

func (h *CallbackHandler) handleCallback(c tb.Context) error {
	data := c.Callback().Data

	switch {
	case strings.HasPrefix(data, "company:"):
		return h.handleCompanySelect(c, data)
	case strings.HasPrefix(data, "med:"):
		return h.handleMedicineSelect(c, data)
	case strings.HasPrefix(data, "tmpl:"):
		return h.handleTemplateSelect(c, data)
	case strings.HasPrefix(data, "confirm:"):
		return h.handleConfirm(c, data)
	case data == "med_done":
		return h.handleMedDone(c)
	case data == "cancel":
		return h.handleCancel(c)
	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func (h *CallbackHandler) handleCompanySelect(c tb.Context, data string) error {
	companyID := strings.TrimPrefix(data, "company:")
	ctx := context.Background()

	userID := c.Sender().ID
	if err := h.fsm.UpdateData(ctx, userID, "company_id", companyID); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Error"})
	}

	company, err := h.supabase.GetCompanyByInviteCode(ctx, companyID)
	if err != nil || company == nil {
		companies, _ := h.supabase.ListCompanies(ctx)
		for _, comp := range companies {
			if comp.ID == companyID {
				company = &comp
				break
			}
		}
	}

	if company == nil {
		return c.Respond(&tb.CallbackResponse{Text: "Company not found"})
	}

	return c.Respond(&tb.CallbackResponse{
		Text: fmt.Sprintf("Selected: %s", company.Name),
	})
}

func (h *CallbackHandler) handleMedicineSelect(c tb.Context, data string) error {
	medicineID := strings.TrimPrefix(data, "med:")
	ctx := context.Background()
	userID := c.Sender().ID

	fsmState, err := h.fsm.GetState(ctx, userID)
	if err != nil || fsmState == nil {
		return c.Respond(&tb.CallbackResponse{Text: "No active flow"})
	}

	// Toggle medicine in selection
	selectedStr := fsmState.Data["selected_medicines"]
	var selected []string
	if selectedStr != "" {
		selected = strings.Split(selectedStr, ",")
	}

	found := false
	for i, id := range selected {
		if id == medicineID {
			selected = append(selected[:i], selected[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		selected = append(selected, medicineID)
	}

	fsmState.Data["selected_medicines"] = strings.Join(selected, ",")
	if err := h.fsm.SetState(ctx, userID, fsmState.State, fsmState.Data, fsmState.Step); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Error"})
	}

	return c.Respond(&tb.CallbackResponse{Text: "Updated"})
}

func (h *CallbackHandler) handleMedDone(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID

	fsmState, err := h.fsm.GetState(ctx, userID)
	if err != nil || fsmState == nil {
		return c.Respond(&tb.CallbackResponse{Text: "No active flow"})
	}

	selectedStr := fsmState.Data["selected_medicines"]
	if selectedStr == "" {
		return c.Respond(&tb.CallbackResponse{Text: "No medicines selected"})
	}

	fsmState.Data["medicine_ids"] = selectedStr
	fsmState.Step = 3
	if err := h.fsm.SetState(ctx, userID, fsmState.State, fsmState.Data, fsmState.Step); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Error"})
	}

	return c.Respond(&tb.CallbackResponse{Text: "Medicines selected. Choose template:"})
}

func (h *CallbackHandler) handleTemplateSelect(c tb.Context, data string) error {
	templateName := strings.TrimPrefix(data, "tmpl:")
	ctx := context.Background()
	userID := c.Sender().ID

	fsmState, err := h.fsm.GetState(ctx, userID)
	if err != nil || fsmState == nil {
		return c.Respond(&tb.CallbackResponse{Text: "No active flow"})
	}

	fsmState.Data["template"] = templateName
	fsmState.Step = 4
	if err := h.fsm.SetState(ctx, userID, fsmState.State, fsmState.Data, fsmState.Step); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Error"})
	}

	return c.Respond(&tb.CallbackResponse{Text: fmt.Sprintf("Template: %s selected. Preview? (yes/no)", templateName)})
}

func (h *CallbackHandler) handleConfirm(c tb.Context, data string) error {
	parts := strings.Split(strings.TrimPrefix(data, "confirm:"), ":")
	if len(parts) != 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Invalid"})
	}

	action := parts[0]
	response := parts[1]
	ctx := context.Background()
	userID := c.Sender().ID

	fsmState, err := h.fsm.GetState(ctx, userID)
	if err != nil || fsmState == nil {
		return c.Respond(&tb.CallbackResponse{Text: "No active flow"})
	}

	if response == "no" {
		h.fsm.ClearState(ctx, userID)
		return c.Respond(&tb.CallbackResponse{Text: "Cancelled"})
	}

	// For compose flow, advance the step
	switch fsmState.State {
	case fsm.StateComposeCampaign:
		if action == "compose" {
			fsmState.Step++
			if fsmState.Step == 4 {
				fsmState.Step = 5
			} else if fsmState.Step == 5 {
				fsmState.Step = 6
			}
			if err := h.fsm.SetState(ctx, userID, fsmState.State, fsmState.Data, fsmState.Step); err != nil {
				return c.Respond(&tb.CallbackResponse{Text: "Error"})
			}
			if fsmState.Step == 4 {
				return c.Respond(&tb.CallbackResponse{Text: "Enter recipient filter (all, region:Addis, tag:pharmacy):"})
			}
			if fsmState.Step == 6 {
				return c.Respond(&tb.CallbackResponse{Text: "Confirm sending campaign? (yes/no)"})
			}
		}
	}

	return c.Respond(&tb.CallbackResponse{Text: "Confirmed"})
}

func (h *CallbackHandler) handleCancel(c tb.Context) error {
	ctx := context.Background()
	h.fsm.ClearState(ctx, c.Sender().ID)
	return c.Respond(&tb.CallbackResponse{Text: "Cancelled"})
}