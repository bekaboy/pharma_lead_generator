package services

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// This file is the admin-facing product CRUD. It sits alongside the older
// Medicine helpers rather than replacing them, because those are called from the
// owner-facing flows and from the CSV importer with a different contract
// (map[string]any, no validation, no normalisation).

// medicineWritableColumns is the allowlist of columns an admin may set through
// UpdateProduct.
//
// A column name cannot be a bound parameter, so anything reaching the SQL from
// a CSV header or a callback payload has to be matched against this set first.
// It also keeps callers away from id, company_id, promotion_status and the media
// ids, which are managed by their own operations.
// productIdentityColumns are the fields that change what a product is, rather
// than what it costs. Editing any of them sends an approved product back for
// review.
var productIdentityColumns = map[string]bool{
	"name": true, "brand": true, "generic_name": true, "strength": true,
	"dosage_form": true, "manufacturer": true, "rx_required": true,
	"product_type": true, "equipment_name": true, "equipment_info": true,
	"origin_country": true, "expiry_date": true,
}

var medicineWritableColumns = map[string]bool{
	"name": true, "category": true, "unit": true, "price": true,
	"stock_qty": true, "expiry_date": true, "notes": true,
	"brand": true, "generic_name": true, "strength": true,
	"dosage_form": true, "manufacturer": true, "pack_size": true,
	"rx_required":  true,
	"product_type": true, "equipment_name": true, "equipment_info": true,
	"origin_country": true, "bulk_price": true, "bulk_min_qty": true,
	"units_per_box": true, "boxes_per_carton": true, "raw_text": true,
}

// EditableProductFields lists the writable columns, for building help text.
func EditableProductFields() []string {
	out := make([]string, 0, len(medicineWritableColumns))
	for name := range medicineWritableColumns {
		if name == "raw_text" {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// validDosageForms mirrors the CHECK constraint added in migration 006.
var validDosageForms = map[string]bool{
	"": true, "tablet": true, "capsule": true, "syrup": true,
	"suspension": true, "injection": true, "ointment": true,
	"cream": true, "drops": true, "inhaler": true, "other": true,
}

// NormalizeProductName produces the upsert key for a catalogue entry. It matches
// exactly what migration 006's backfill does, so a row created before the
// migration and one created now agree on identity.
func NormalizeProductName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

// Product kinds. Equipment is not a medicine but is sold from the same
// catalogue, so both share one table and one editor. General is the explicit
// "no type" value: skipping the type question must not silently record medicine.
const (
	ProductTypeMedicine  = "medicine"
	ProductTypeEquipment = "equipment"
	ProductTypeGeneral   = "general"
)

// ProductTypeOptions lists the kinds offered by the product builder. General is
// reached through Skip rather than offered as a fourth button.
func ProductTypeOptions() []string {
	return []string{ProductTypeMedicine, ProductTypeEquipment}
}

// ValidProductType reports whether v is a supported product kind. The empty
// value remains valid for rows and callers created before the general type.
func ValidProductType(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", ProductTypeMedicine, ProductTypeEquipment, ProductTypeGeneral:
		return true
	}
	return false
}

// ProductTypeLabel renders a product kind for a screen.
func ProductTypeLabel(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case ProductTypeEquipment:
		return "Equipment"
	case ProductTypeGeneral:
		return "General / no type"
	}
	return "Medicine"
}

// ComposeProductName builds the display name from the parts the operator
// actually enters.
//
// The old builder asked for a free-form name first, which is where "Panadol",
// "panadol 500" and "Panadol 500mg tablets" all became different products. The
// name is now derived: the identifying part (generic for a medicine, equipment
// name for equipment, brand when nothing else is known) followed by the
// strength.
func ComposeProductName(productType, brand, genericName, equipmentName, strength string) string {
	productType = strings.ToLower(strings.TrimSpace(productType))
	brand = strings.TrimSpace(brand)
	genericName = strings.TrimSpace(genericName)
	equipmentName = strings.TrimSpace(equipmentName)
	strength = strings.TrimSpace(strength)

	base := genericName
	if productType == ProductTypeEquipment {
		base = equipmentName
		if base == "" {
			base = genericName
		}
	}
	if base == "" {
		base = equipmentName
	}
	if base == "" {
		base = brand
	}
	if base == "" {
		base = "Unnamed product"
	}

	name := base
	if strength != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(strength)) {
		name += " " + strength
	}
	return strings.Join(strings.Fields(name), " ")
}

// UpdateProduct applies a partial, validated update to one product.
//
// It is scoped by (company_id, product id) so a caller cannot reach a product
// belonging to another organisation, and it maintains the two derived columns
// that would otherwise silently go stale: normalised_name, which is the CSV
// upsert key, and stock_updated_at, which drives the stock-change views.
func (c *SupabaseClient) UpdateProduct(ctx context.Context, companyID, productID string, byAdmin int64, updates map[string]string) (int, error) {
	if len(updates) == 0 {
		return 0, nil
	}

	values := make(map[string]any, len(updates))
	for key, raw := range updates {
		if !medicineWritableColumns[key] {
			return 0, fmt.Errorf("field %q cannot be edited", key)
		}
		if key != "raw_text" {
			raw = strings.TrimSpace(raw)
		}

		switch key {
		case "price", "bulk_price":
			if raw == "" {
				values[key] = 0.0
				continue
			}
			price, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64)
			if err != nil {
				return 0, fmt.Errorf("%s must be a number, got %q", key, raw)
			}
			if price < 0 {
				return 0, fmt.Errorf("%s must not be negative", key)
			}
			values[key] = price

		case "stock_qty", "bulk_min_qty", "units_per_box", "boxes_per_carton":
			if raw == "" {
				values[key] = 0
				if key == "stock_qty" {
					values["stock_updated_at"] = time.Now()
				}
				continue
			}
			n, err := strconv.Atoi(strings.ReplaceAll(raw, ",", ""))
			if err != nil {
				return 0, fmt.Errorf("%s must be a whole number, got %q", key, raw)
			}
			if n < 0 {
				return 0, fmt.Errorf("%s must not be negative", key)
			}
			values[key] = n
			if key == "stock_qty" {
				values["stock_updated_at"] = time.Now()
			}

		case "expiry_date":
			if raw == "" {
				values[key] = nil
				continue
			}
			t, err := time.Parse("2006-01-02", raw)
			if err != nil {
				return 0, fmt.Errorf("expiry_date must be YYYY-MM-DD, got %q", raw)
			}
			values[key] = t

		case "rx_required":
			values[key] = parseFlexibleBool(raw, false)

		case "dosage_form":
			v := strings.ToLower(raw)
			if v != "" && !validDosageForms[v] {
				return 0, fmt.Errorf("dosage_form must be one of: %s", strings.Join(DosageFormOptions(), ", "))
			}
			values[key] = v

		case "product_type":
			v := strings.ToLower(raw)
			if v == "" {
				v = ProductTypeGeneral
			}
			if !ValidProductType(v) {
				return 0, fmt.Errorf("product_type must be medicine, equipment or general, got %q", raw)
			}
			values[key] = v

		case "name":
			if raw == "" {
				return 0, fmt.Errorf("name cannot be empty")
			}
			if utf8.RuneCountInString(raw) > 200 {
				return 0, fmt.Errorf("name is too long (max 200 characters)")
			}
			values[key] = raw
			// Keep the upsert key in step with the display name, otherwise the
			// next catalogue import would add a second row instead of updating
			// this one.
			values["normalised_name"] = NormalizeProductName(raw)

		case "raw_text":
			if utf8.RuneCountInString(raw) > 3500 {
				return 0, fmt.Errorf("raw_text is too long (max 3500 characters)")
			}
			values[key] = raw

		default:
			values[key] = raw
		}
	}

	// Identity and claims edits invalidate an approval: the product that was
	// approved is no longer the product on the row. Commercial fields (price,
	// stock, packaging) stay live so an importer can correct a price without
	// disappearing from the catalogue.
	identityChanged := false
	for key := range values {
		if productIdentityColumns[key] {
			identityChanged = true
			break
		}
	}

	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Strings(columns)

	setClause := make([]string, 0, len(columns)+2)
	args := []any{companyID, productID}
	for i, column := range columns {
		args = append(args, values[column])
		setClause = append(setClause, fmt.Sprintf("%s = $%d", column, i+3))
	}
	if identityChanged {
		// Only an approved product loses its approval. A draft stays a draft
		// and a rejected row stays rejected until it is resubmitted; otherwise
		// an ordinary admin correction would silently queue it for review.
		setClause = append(setClause,
			fmt.Sprintf("promotion_status = CASE WHEN promotion_status = '%s' THEN '%s' ELSE promotion_status END",
				PromotionApproved, PromotionSubmitted),
			"promotion_requested_at = CASE WHEN promotion_status = 'approved' THEN now() ELSE promotion_requested_at END",
		)
	}

	// Scoped by company_id as well as id: a short id resolved to the wrong
	// organisation would otherwise still be writable.
	query := "UPDATE medicines SET " + strings.Join(setClause, ", ") +
		" WHERE company_id = $1 AND id = $2"
	tag, err := c.pool.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrNotFound
	}

	c.audit(ctx, byAdmin, "product.update", "medicines", productID, map[string]any{
		"fields": strings.Join(columns, ","),
	})
	return int(tag.RowsAffected()), nil
}

// DeleteProduct removes a product, scoped to its organisation.
//
// Hard delete rather than soft: a catalogue row is bulk-imported and bulk
// corrected, so an operator needs to be able to clear a mistake immediately.
func (c *SupabaseClient) DeleteProduct(ctx context.Context, companyID, productID string, byAdmin int64) error {
	tag, err := c.pool.Exec(ctx,
		`DELETE FROM medicines WHERE company_id = $1 AND id = $2`, companyID, productID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	c.audit(ctx, byAdmin, "product.delete", "medicines", productID, nil)
	return nil
}

// NewProduct is the input for CreateProduct.
type NewProduct struct {
	CompanyID    string
	Name         string
	Category     string
	Unit         string
	Price        float64
	StockQty     int
	ExpiryDate   *time.Time
	Notes        string
	Brand        string
	GenericName  string
	Strength     string
	DosageForm   string
	Manufacturer string
	PackSize     string
	RxRequired   bool

	ProductType    string
	EquipmentName  string
	EquipmentInfo  string
	OriginCountry  string
	BulkPrice      float64
	BulkMinQty     int
	UnitsPerBox    int
	BoxesPerCarton int
	RawText        string
	// PromotionStatus defaults to draft for an admin-built product. Importer
	// self-service starts at submitted so the operator sees it for review.
	PromotionStatus string
}

// CreateProduct inserts a product, or reports that the organisation already
// has one with the same name.
//
// A catalogue can legitimately hold two entries differing only in manufacturer
// or pack size, so the conflict check compares on the normalised name only and
// surfaces the existing row for the operator to decide -- it does not silently
// update, because an import may be about to do that.
func (c *SupabaseClient) CreateProduct(ctx context.Context, in NewProduct, byAdmin int64) (*MedicineListItem, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = ComposeProductName(in.ProductType, in.Brand, in.GenericName,
			in.EquipmentName, in.Strength)
	}
	if in.Name == "" || in.Name == "Unnamed product" {
		return nil, fmt.Errorf("a product needs at least a generic name, an equipment name or a brand")
	}
	if utf8.RuneCountInString(in.Name) > 200 {
		return nil, fmt.Errorf("product name is too long (max 200 characters)")
	}
	if in.Price < 0 || in.BulkPrice < 0 {
		return nil, fmt.Errorf("prices must not be negative")
	}
	if in.StockQty < 0 || in.BulkMinQty < 0 || in.UnitsPerBox < 0 || in.BoxesPerCarton < 0 {
		return nil, fmt.Errorf("quantities must not be negative")
	}
	if !validDosageForms[in.DosageForm] {
		return nil, fmt.Errorf("dosage_form must be one of: %s", strings.Join(DosageFormOptions(), ", "))
	}
	if in.ProductType == "" {
		in.ProductType = ProductTypeMedicine
	}
	if !ValidProductType(in.ProductType) {
		return nil, fmt.Errorf("product_type must be medicine, equipment or general")
	}
	if in.PromotionStatus == "" {
		in.PromotionStatus = PromotionDraft
	}

	var requestedAt any
	if in.PromotionStatus == PromotionSubmitted {
		requestedAt = time.Now()
	}

	normalised := NormalizeProductName(in.Name)

	var existingID string
	err := c.pool.QueryRow(ctx, `
		SELECT id FROM medicines WHERE company_id = $1 AND normalised_name = $2 LIMIT 1
	`, in.CompanyID, normalised).Scan(&existingID)
	if err == nil {
		return nil, fmt.Errorf("this organisation already has %q (%s)", in.Name, existingID)
	}
	if !errors.Is(err, errNoRowsSentinel) {
		return nil, err
	}

	row := c.pool.QueryRow(ctx, `
		INSERT INTO medicines (
			company_id, name, normalised_name, category, unit, price, stock_qty, expiry_date, notes,
			brand, generic_name, strength, dosage_form, manufacturer, pack_size, rx_required, stock_updated_at,
			product_type, equipment_name, equipment_info, origin_country,
			bulk_price, bulk_min_qty, units_per_box, boxes_per_carton, raw_text,
			promotion_status, promotion_requested_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16, now(),
		          $17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)
		RETURNING id
	`, in.CompanyID, in.Name, normalised, in.Category, in.Unit, in.Price, in.StockQty,
		in.ExpiryDate, in.Notes, in.Brand, in.GenericName, in.Strength, in.DosageForm,
		in.Manufacturer, in.PackSize, in.RxRequired,
		in.ProductType, in.EquipmentName, in.EquipmentInfo, in.OriginCountry,
		in.BulkPrice, in.BulkMinQty, in.UnitsPerBox, in.BoxesPerCarton, in.RawText,
		in.PromotionStatus, requestedAt)

	var id string
	if err := row.Scan(&id); err != nil {
		return nil, err
	}

	c.audit(ctx, byAdmin, "product.create", "medicines", id, map[string]any{
		"name": in.Name, "company_id": in.CompanyID,
	})
	// The caller already resolved the workspace to create the row; read it back
	// through the same tenant filter rather than assuming it.
	ws, err := c.WorkspaceForCompanyID(ctx, in.CompanyID)
	if err != nil {
		return nil, err
	}
	return c.ProductByShortID(ctx, ws, ShortID(id))
}

// DosageFormOptions lists the forms accepted by the catalogue filter chips,
// excluding the empty form, which means "not recorded".
func DosageFormOptions() []string {
	all := []string{"tablet", "capsule", "syrup", "suspension", "injection",
		"ointment", "cream", "drops", "inhaler", "other"}
	out := make([]string, 0, len(all))
	for _, f := range all {
		if validDosageForms[f] {
			out = append(out, f)
		}
	}
	return out
}

func parseFlexibleBool(raw string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "y", "1", "on":
		return true
	case "false", "no", "n", "0", "off":
		return false
	}
	return def
}
