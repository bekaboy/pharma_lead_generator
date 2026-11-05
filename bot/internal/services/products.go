package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Product review states. A company submits products to the promotional
// organisation; an admin approves or rejects them.
const (
	PromotionDraft     = "draft"
	PromotionSubmitted = "submitted"
	PromotionApproved  = "approved"
	PromotionRejected  = "rejected"
)

// MedicineListItem is a catalogue row as shown to owners and admins.
type MedicineListItem struct {
	ID              string     `json:"id"`
	ShortID         string     `json:"short_id"`
	CompanyID       string     `json:"company_id"`
	CompanyName     string     `json:"company_name"`
	CompanyLocation string     `json:"company_location"`
	CompanyPhone    string     `json:"company_phone"`
	Name            string     `json:"name"`
	Category        string     `json:"category"`
	Unit            string     `json:"unit"`
	Price           float64    `json:"price"`
	StockQty        int        `json:"stock_qty"`
	ExpiryDate      *time.Time `json:"expiry_date,omitempty"`
	Notes           string     `json:"notes"`
	PromotionStatus string     `json:"promotion_status"`
	RejectionReason string     `json:"rejection_reason"`
	SubmittedAt     *time.Time `json:"submitted_at,omitempty"`
	ReviewedAt      *time.Time `json:"reviewed_at,omitempty"`

	// Pharmaceutical detail. "Paracetamol" alone is ambiguous: a distributor
	// needs to distinguish 500mg tablets from 125mg/5ml syrup.
	Brand        string `json:"brand"`
	GenericName  string `json:"generic_name"`
	Strength     string `json:"strength"`
	DosageForm   string `json:"dosage_form"`
	Manufacturer string `json:"manufacturer"`
	PackSize     string `json:"pack_size"`
	RxRequired   bool   `json:"rx_required"`

	// Equipment, origin, packaging and bulk pricing fill out a catalogue that
	// is not only medicines.
	ProductType    string  `json:"product_type"`
	EquipmentName  string  `json:"equipment_name"`
	EquipmentInfo  string  `json:"equipment_info"`
	OriginCountry  string  `json:"origin_country"`
	BulkPrice      float64 `json:"bulk_price"`
	BulkMinQty     int     `json:"bulk_min_qty"`
	UnitsPerBox    int     `json:"units_per_box"`
	BoxesPerCarton int     `json:"boxes_per_carton"`

	// HasImage is a boolean rather than the media id because the browse views
	// only need to decide whether to show an image or the "no photo" chip.
	HasImage bool `json:"has_image"`
}

// medicineColumns is the projection shared by the list and detail reads. Kept
// in one place so a new catalogue field cannot be added to FindProducts and
// forgotten in ProductByShortID, which would make the two disagree about the
// scan order -- a failure that shows up as "product not found" rather than as a
// clear error.
const medicineColumns = `
	m.id, m.short_id, m.company_id, co.name, COALESCE(co.location,''), COALESCE(co.phone,''),
	m.name, COALESCE(m.category,''), COALESCE(m.unit,''),
	COALESCE(m.price,0), COALESCE(m.stock_qty,0), m.expiry_date, COALESCE(m.notes,''),
	m.promotion_status, COALESCE(m.rejection_reason,''), m.submitted_at, m.reviewed_at,
	COALESCE(m.brand,''), COALESCE(m.generic_name,''), COALESCE(m.strength,''),
	COALESCE(m.dosage_form,''), COALESCE(m.manufacturer,''), COALESCE(m.pack_size,''),
	COALESCE(m.rx_required,false),
	COALESCE(m.product_type,'medicine'), COALESCE(m.equipment_name,''),
	COALESCE(m.equipment_info,''), COALESCE(m.origin_country,''),
	COALESCE(m.bulk_price,0), COALESCE(m.bulk_min_qty,0),
	COALESCE(m.units_per_box,0), COALESCE(m.boxes_per_carton,0),
	(m.image_media_id IS NOT NULL)`

// scanMedicine reads one row in medicineColumns order.
func scanMedicine(row pgx.Row) (*MedicineListItem, error) {
	var m MedicineListItem
	err := row.Scan(&m.ID, &m.ShortID, &m.CompanyID, &m.CompanyName, &m.CompanyLocation, &m.CompanyPhone,
		&m.Name, &m.Category,
		&m.Unit, &m.Price, &m.StockQty, &m.ExpiryDate, &m.Notes,
		&m.PromotionStatus, &m.RejectionReason, &m.SubmittedAt, &m.ReviewedAt,
		&m.Brand, &m.GenericName, &m.Strength, &m.DosageForm, &m.Manufacturer,
		&m.PackSize, &m.RxRequired,
		&m.ProductType, &m.EquipmentName, &m.EquipmentInfo, &m.OriginCountry,
		&m.BulkPrice, &m.BulkMinQty, &m.UnitsPerBox, &m.BoxesPerCarton,
		&m.HasImage)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// SubmitMedicines moves a company's draft products to submitted. It returns the
// number actually submitted so the caller can report honestly when some rows
// were already submitted or rejected.
func (c *SupabaseClient) SubmitMedicines(ctx context.Context, companyID string) (int, error) {
	tag, err := c.pool.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $2, submitted_at = now()
		 WHERE company_id = $1
		   AND promotion_status = $3
		  
	`, companyID, PromotionSubmitted, PromotionDraft)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ListSubmissions returns products awaiting review, newest first.
func (c *SupabaseClient) ListSubmissions(ctx context.Context, workspaceID, companyID string, limit int) ([]MedicineListItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, nil
	}

	args := []any{workspaceID, PromotionSubmitted}
	where := `co.workspace_id = $1 AND m.promotion_status = $2`
	if companyID != "" {
		where += ` AND m.company_id = $3`
		args = append(args, companyID)
	}

	rows, err := c.pool.Query(ctx, `
		SELECT`+medicineColumns+`
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id
		 WHERE `+where+`
		 ORDER BY m.submitted_at DESC NULLS LAST
		 LIMIT $`+fmt.Sprint(len(args)+1), append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return collectMedicines(rows)
}

// ListCompanyProducts returns one company's catalogue with review state.
//
// This is the legacy unpaged listing, kept for the small owner-facing views.
// New code should use FindProducts, which pages: at a few hundred products per
// organisation this returns more rows than a Telegram message can carry.
func (c *SupabaseClient) ListCompanyProducts(ctx context.Context, companyID string) ([]MedicineListItem, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT`+medicineColumns+`
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id
		 WHERE m.company_id = $1
		 ORDER BY m.name
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return collectMedicines(rows)
}

// collectMedicines drains a rows set into catalogue items.
func collectMedicines(rows pgx.Rows) ([]MedicineListItem, error) {
	out := []MedicineListItem{}
	for rows.Next() {
		m, err := scanMedicine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// ReviewMedicine approves or rejects a submitted product.
func (c *SupabaseClient) ReviewMedicine(ctx context.Context, medicineID string, approve bool, reason string, byAdmin int64) error {
	status := PromotionApproved
	if !approve {
		status = PromotionRejected
		reason = strings.TrimSpace(reason)
		if reason == "" {
			return fmt.Errorf("a reason is required when rejecting a product")
		}
	}

	tag, err := c.pool.Exec(ctx, `
		UPDATE medicines
		   SET promotion_status = $2, reviewed_at = now(), reviewed_by = $3,
		       rejection_reason = NULLIF($4, '')
		 WHERE id = $1 AND promotion_status = $5
	`, medicineID, status, byAdmin, reason, PromotionSubmitted)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("no submitted product with that id")
	}
	return nil
}

// CountSubmissions powers the admin dashboard.
func (c *SupabaseClient) CountSubmissions(ctx context.Context, workspaceID string) (int, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return 0, nil
	}
	var n int
	err := c.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM medicines m
		 JOIN companies co ON co.id = m.company_id
		WHERE co.workspace_id = $1 AND m.promotion_status = $2
	`, workspaceID, PromotionSubmitted).Scan(&n)
	return n, errors.Join(err)
}
