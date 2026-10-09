package fsm

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// ===================== State Definitions =====================

const (
	StateIdle            = "idle"
	StateCompanyRegister = "company_register"
	// StateCompanySelfRegister is owner-initiated signup (company name entry).
	StateCompanySelfRegister = "company_self_register"
	StateAddMedicine         = "add_medicine"
	StateEditMedicine        = "edit_medicine"
	StateBulkUpload          = "bulk_upload"
	StateComposeCampaign     = "compose_campaign"
	StateComposeSelectCo     = "compose_select_company"
	StateComposeSelectMed    = "compose_select_medicines"
	StateComposeTemplate     = "compose_template"
	StateComposePreview      = "compose_preview"
	StateComposeRecipients   = "compose_recipients"
	StateComposeConfirm      = "compose_confirm"
)

const (
	StepAddMedicineName     = 1
	StepAddMedicineCategory = 2
	StepAddMedicinePrice    = 3
	StepAddMedicineStock    = 4
	StepAddMedicineExpiry   = 5
	StepAddMedicineUnit     = 6
	StepAddMedicineNotes    = 7
	StepAddMedicineConfirm  = 8
)

const (
	StepComposeCompany    = 1
	StepComposeMedicines  = 2
	StepComposeTemplate   = 3
	StepComposePreview    = 4
	StepComposeRecipients = 5
	StepComposeConfirm    = 6
)

// ===================== FSM Manager =====================

type Manager struct {
	redis  Store
	shared bool
}

func NewManager(store Store) *Manager {
	_, shared := store.(*services.UpstashClient)
	return &Manager{redis: store, shared: shared}
}

// Shared reports whether conversation state survives a restart.
func (m *Manager) Shared() bool { return m.shared }

func (m *Manager) GetState(ctx context.Context, userID int64) (*services.FSMState, error) {
	return m.redis.GetFSM(ctx, userID)
}

func (m *Manager) SetState(ctx context.Context, userID int64, state string, data map[string]string, step int) error {
	fsm := &services.FSMState{
		UserID:    userID,
		State:     state,
		Data:      data,
		Step:      step,
		UpdatedAt: time.Now(),
	}
	return m.redis.SetFSM(ctx, fsm)
}

func (m *Manager) ClearState(ctx context.Context, userID int64) error {
	return m.redis.ClearFSM(ctx, userID)
}

func (m *Manager) UpdateData(ctx context.Context, userID int64, key, value string) error {
	fsm, err := m.GetState(ctx, userID)
	if err != nil {
		return err
	}
	if fsm == nil {
		fsm = &services.FSMState{UserID: userID, Data: make(map[string]string)}
	}
	if fsm.Data == nil {
		fsm.Data = make(map[string]string)
	}
	fsm.Data[key] = value
	return m.redis.SetFSM(ctx, fsm)
}

func (m *Manager) GetData(ctx context.Context, userID int64, key string) (string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return "", err
	}
	return fsm.Data[key], nil
}

// ===================== Company Registration Flow =====================

func (m *Manager) StartCompanyRegistration(ctx context.Context, userID int64, inviteCode string) error {
	return m.SetState(ctx, userID, StateCompanyRegister, map[string]string{
		"invite_code": inviteCode,
	}, 1)
}

func (m *Manager) CompleteCompanyRegistration(ctx context.Context, userID int64) (string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return "", fmt.Errorf("no active registration")
	}
	inviteCode := fsm.Data["invite_code"]
	if err := m.ClearState(ctx, userID); err != nil {
		return "", err
	}
	return inviteCode, nil
}

// ===================== Add Medicine Flow =====================

func (m *Manager) StartAddMedicine(ctx context.Context, userID int64) error {
	return m.SetState(ctx, userID, StateAddMedicine, map[string]string{
		"step": strconv.Itoa(StepAddMedicineName),
	}, StepAddMedicineName)
}

func (m *Manager) HandleAddMedicineStep(ctx context.Context, userID int64, input string) (string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return "", fmt.Errorf("no active flow")
	}

	step := fsm.Step
	switch step {
	case StepAddMedicineName:
		if len(strings.TrimSpace(input)) < 2 {
			return "Medicine name too short. Please enter a valid name:", nil
		}
		fsm.Data["name"] = strings.TrimSpace(input)
		fsm.Step = StepAddMedicineCategory
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter category (e.g., VICRYL, INJ MED, SYRINGE):", nil

	case StepAddMedicineCategory:
		fsm.Data["category"] = strings.TrimSpace(input)
		fsm.Step = StepAddMedicinePrice
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter price (e.g., 430.00):", nil

	case StepAddMedicinePrice:
		price, err := strconv.ParseFloat(strings.ReplaceAll(input, ",", "."), 64)
		if err != nil || price < 0 {
			return "Invalid price. Enter a number like 430.00:", nil
		}
		fsm.Data["price"] = fmt.Sprintf("%.2f", price)
		fsm.Step = StepAddMedicineStock
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter stock quantity (e.g., 100):", nil

	case StepAddMedicineStock:
		stock, err := strconv.Atoi(strings.TrimSpace(input))
		if err != nil || stock < 0 {
			return "Invalid quantity. Enter a number like 100:", nil
		}
		fsm.Data["stock"] = input
		fsm.Step = StepAddMedicineExpiry
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter expiry date (YYYY-MM-DD) or skip:", nil

	case StepAddMedicineExpiry:
		if strings.TrimSpace(input) != "" {
			if _, err := time.Parse("2006-01-02", strings.TrimSpace(input)); err != nil {
				return "Invalid date format. Use YYYY-MM-DD or skip:", nil
			}
			fsm.Data["expiry"] = strings.TrimSpace(input)
		}
		fsm.Step = StepAddMedicineUnit
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter unit (box, vial, carton) [default: box]:", nil

	case StepAddMedicineUnit:
		unit := strings.TrimSpace(input)
		if unit == "" {
			unit = "box"
		}
		fsm.Data["unit"] = unit
		fsm.Step = StepAddMedicineNotes
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter notes (optional) or skip:", nil

	case StepAddMedicineNotes:
		fsm.Data["notes"] = strings.TrimSpace(input)
		fsm.Step = StepAddMedicineConfirm
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		// Show summary
		summary := fmt.Sprintf("Confirm medicine:\nName: %s\nCategory: %s\nPrice: %s ETB\nStock: %s\nUnit: %s\nExpiry: %s\nNotes: %s\n\nConfirm? (yes/no)",
			fsm.Data["name"], fsm.Data["category"], fsm.Data["price"], fsm.Data["stock"], fsm.Data["unit"], fsm.Data["expiry"], fsm.Data["notes"])
		return summary, nil

	case StepAddMedicineConfirm:
		if strings.ToLower(strings.TrimSpace(input)) != "yes" {
			m.ClearState(ctx, userID)
			return "Cancelled.", nil
		}
		// Return the data for handler to save
		return "__COMPLETE__", nil

	default:
		return "Unknown step. Cancelling.", nil
	}
}

func (m *Manager) GetMedicineData(ctx context.Context, userID int64) (map[string]string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return nil, err
	}
	return fsm.Data, nil
}

// ===================== Compose Campaign Flow =====================

func (m *Manager) StartComposeCampaign(ctx context.Context, userID int64) error {
	return m.SetState(ctx, userID, StateComposeCampaign, map[string]string{
		"step": strconv.Itoa(StepComposeCompany),
	}, StepComposeCompany)
}

func (m *Manager) HandleComposeStep(ctx context.Context, userID int64, input string) (string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return "", fmt.Errorf("no active flow")
	}

	step := fsm.Step
	switch step {
	case StepComposeCompany:
		fsm.Data["company_id"] = strings.TrimSpace(input)
		fsm.Step = StepComposeMedicines
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter medicine IDs (comma-separated) or 'all':", nil

	case StepComposeMedicines:
		fsm.Data["medicine_ids"] = strings.TrimSpace(input)
		fsm.Step = StepComposeTemplate
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter template name (promo_standard, flash_sale, new_stock, custom):", nil

	case StepComposeTemplate:
		fsm.Data["template"] = strings.TrimSpace(input)
		fsm.Step = StepComposePreview
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "__PREVIEW__", nil

	case StepComposePreview:
		if strings.ToLower(strings.TrimSpace(input)) != "yes" {
			m.ClearState(ctx, userID)
			return "Cancelled.", nil
		}
		fsm.Step = StepComposeRecipients
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "Enter recipient filter (all, region:Addis, tag:pharmacy) or 'all':", nil

	case StepComposeRecipients:
		fsm.Data["recipients"] = strings.TrimSpace(input)
		fsm.Step = StepComposeConfirm
		if err := m.redis.SetFSM(ctx, fsm); err != nil {
			return "", err
		}
		return "__CONFIRM__", nil

	case StepComposeConfirm:
		if strings.ToLower(strings.TrimSpace(input)) != "yes" {
			m.ClearState(ctx, userID)
			return "Cancelled.", nil
		}
		return "__COMPLETE__", nil

	default:
		return "Unknown step. Cancelling.", nil
	}
}

func (m *Manager) GetComposeData(ctx context.Context, userID int64) (map[string]string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return nil, err
	}
	return fsm.Data, nil
}

// ===================== Helpers =====================

func (m *Manager) IsInFlow(ctx context.Context, userID int64) (bool, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return false, err
	}
	return fsm.State != StateIdle, nil
}

func (m *Manager) GetCurrentState(ctx context.Context, userID int64) (string, error) {
	fsm, err := m.GetState(ctx, userID)
	if err != nil || fsm == nil {
		return StateIdle, err
	}
	return fsm.State, nil
}

// ===================== Inline Keyboard Helpers =====================

func CompanySelectKeyboard(companies []*services.Company) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	var rows []tb.Row
	for _, c := range companies {
		btn := m.Data(fmt.Sprintf("%s (%s)", c.Name, c.InviteCode), fmt.Sprintf("company:%s", c.ID))
		rows = append(rows, m.Row(btn))
	}
	btn := m.Data("Cancel", "cancel")
	rows = append(rows, m.Row(btn))
	m.Inline(rows...)
	return m
}

func MedicineSelectKeyboard(medicines []*services.Medicine, selected []string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	var rows []tb.Row
	for _, med := range medicines {
		checked := ""
		for _, s := range selected {
			if s == med.ID {
				checked = "✅ "
				break
			}
		}
		btn := m.Data(fmt.Sprintf("%s%s - %s ETB", checked, med.Name, formatPrice(med.Price)), fmt.Sprintf("med:%s", med.ID))
		rows = append(rows, m.Row(btn))
	}
	rows = append(rows, m.Row(m.Data("Done", "med_done"), m.Data("Cancel", "cancel")))
	m.Inline(rows...)
	return m
}

func TemplateSelectKeyboard() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	rows := []tb.Row{
		m.Row(m.Data("Promo Standard", "tmpl:promo_standard"), m.Data("Flash Sale", "tmpl:flash_sale")),
		m.Row(m.Data("New Stock", "tmpl:new_stock"), m.Data("Custom", "tmpl:custom")),
		m.Row(m.Data("Cancel", "cancel")),
	}
	m.Inline(rows...)
	return m
}

func ConfirmKeyboard(action string) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	m.Inline(
		m.Row(m.Data("✅ Yes", fmt.Sprintf("confirm:%s:yes", action)), m.Data("❌ No", fmt.Sprintf("confirm:%s:no", action))),
	)
	return m
}

func formatPrice(price float64) string {
	return fmt.Sprintf("%.2f", price)
}
