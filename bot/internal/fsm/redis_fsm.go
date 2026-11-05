package fsm

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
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
	// Admin-driven builders: a guided pass over the fields /org new and
	// /product add cannot accept on one command line.
	StateCompanySetup  = "company_setup"
	StateProductCreate = "product_create"
	// StateProductImage is the final, skippable step after a manual product
	// has been created: the product row exists, but its picture does not yet.
	StateProductImage = "product_image"
	// The contacts stage: no per-row questions, but tracked so an
	// interrupted onboarding can be resumed.
	StateContacts = "contacts"
	// StateContactsCheck is the operator's customer-contact lookup and append
	// flow. It is intentionally not part of onboarding.
	StateContactsCheck = "contacts_check"
	// A free-text search over organisations, started from the search button.
	StateOrgSearch = "org_search"
	// StateStaffAdd is the one-value prompt behind the staff screen's Add
	// button: the Telegram id cannot be a button, so the next text is consumed
	// here rather than by the owner flows.
	StateStaffAdd = "staff_add"
	// A single organisation field being edited from the profile card. The
	// field name and organisation travel in Data, so one state covers every
	// editable column rather than one state per column.
	StateOrgEditField = "org_edit_field"
	// A licence upload opened from the organisation card. The company travels
	// in Data, so a JPG sent as a document is not mistaken for a product image.
	StateOrgLicenceUpload = "org_licence_upload"
	// The same for one product field. The product and field travel in Data.
	StateProductEditField = "product_edit_field"
	StateProductSearch    = "product_search"
	StateProductPaste     = "product_paste"
	StateProductRawEdit   = "product_raw_edit"
	StateProductReview    = "product_review"
	// The channel composer: importer, selected products and destination travel
	// in Data. Every step is a button, so the state is a scratchpad rather than
	// a text prompt.
	StateChannelPost = "channel_post"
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

// ===================== Active entity context =====================

// Keys used in the active context map.
const (
	ActiveKeyOrg     = "org"
	ActiveKeyProduct = "product"
)

// SetActiveOrg records which organisation the operator is working on, so a bare
// file upload knows where to land without the operator restating it.
func (m *Manager) SetActiveOrg(ctx context.Context, userID int64, orgShort string) error {
	current, _ := m.redis.GetActiveContext(ctx, userID)
	if current == nil {
		current = map[string]string{}
	}
	current[ActiveKeyOrg] = orgShort
	return m.redis.SetActiveContext(ctx, userID, current)
}

// ActiveOrgShort returns the organisation the operator last opened, or "".
func (m *Manager) ActiveOrgShort(ctx context.Context, userID int64) string {
	current, err := m.redis.GetActiveContext(ctx, userID)
	if err != nil || current == nil {
		return ""
	}
	return current[ActiveKeyOrg]
}

// SetActiveProduct records which product the operator last opened, so an
// attached photo attaches to it.
func (m *Manager) SetActiveProduct(ctx context.Context, userID int64, productShort string) error {
	current, _ := m.redis.GetActiveContext(ctx, userID)
	if current == nil {
		current = map[string]string{}
	}
	current[ActiveKeyProduct] = productShort
	return m.redis.SetActiveContext(ctx, userID, current)
}

// ActiveProductShort returns the product the operator last opened, or "".
func (m *Manager) ActiveProductShort(ctx context.Context, userID int64) string {
	current, err := m.redis.GetActiveContext(ctx, userID)
	if err != nil || current == nil {
		return ""
	}
	return current[ActiveKeyProduct]
}

// ClearActiveContext forgets both the organisation and product the operator was
// last viewing, so a later upload cannot silently attach to a stale entity.
func (m *Manager) ClearActiveContext(ctx context.Context, userID int64) error {
	return m.redis.ClearActiveContext(ctx, userID)
}
