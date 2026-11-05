package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Producing the staged rows for an import: diff each parsed record against what
// is already stored, and record both the value to write and the value that would
// be overwritten.

// StageProductImports diffs a parsed catalogue against an organisation's products.
func (c *SupabaseClient) StageProductImports(ctx context.Context, companyID, fileName string, medicines []Medicine, byAdmin int64) (*ImportBatch, error) {
	return c.stageProductImports(ctx, companyID, fileName, medicines, byAdmin, 2)
}

func (c *SupabaseClient) StagePastedProductImports(ctx context.Context, companyID string, medicines []Medicine, byAdmin int64) (*ImportBatch, error) {
	return c.stageProductImports(ctx, companyID, "Pasted products", medicines, byAdmin, 1)
}

func (c *SupabaseClient) stageProductImports(ctx context.Context, companyID, fileName string, medicines []Medicine, byAdmin int64, firstRow int) (*ImportBatch, error) {
	existing, err := c.existingProductState(ctx, companyID)
	if err != nil {
		return nil, err
	}

	rows := make([]ImportRow, 0, len(medicines))
	for i, m := range medicines {
		row := ImportRow{
			RowNumber: i + firstRow,
			Key:       NormalizeProductName(m.Name),
			Payload:   productPayload(m),
		}
		if row.Key == "" {
			row.Action = ImportError
			row.Error = "the product name is empty"
			rows = append(rows, row)
			continue
		}

		previous, found := existing[row.Key]
		if !found {
			row.Action = ImportNew
			rows = append(rows, row)
			continue
		}

		row.Previous = previous
		if productPayloadEqual(previous, row.Payload) {
			row.Action = ImportUnchanged
		} else {
			row.Action = ImportUpdated
		}
		rows = append(rows, row)
	}

	return c.StageImport(ctx, ImportProducts, companyID, fileName, rows, byAdmin)
}

// StageContactImports diffs a parsed contact list against an organisation's contacts.
func (c *SupabaseClient) StageContactImports(ctx context.Context, companyID, fileName string, buyers []Buyer, byAdmin int64) (*ImportBatch, error) {
	existing, err := c.existingContactState(ctx, companyID)
	if err != nil {
		return nil, err
	}

	rows := make([]ImportRow, 0, len(buyers))
	for i, b := range buyers {
		row := ImportRow{
			RowNumber: i + 2,
			Key:       NormalizeShortID(b.Phone),
			Payload:   contactPayload(b),
		}
		if row.Key == "" {
			row.Action = ImportError
			row.Error = "the phone number is unusable"
			rows = append(rows, row)
			continue
		}

		previous, found := existing[row.Key]
		if !found {
			row.Action = ImportNew
			rows = append(rows, row)
			continue
		}

		row.Previous = previous
		if contactPayloadEqual(previous, row.Payload) {
			row.Action = ImportUnchanged
		} else {
			row.Action = ImportUpdated
		}
		rows = append(rows, row)
	}

	return c.StageImport(ctx, ImportContacts, companyID, fileName, rows, byAdmin)
}

// existingProductState loads an organisation's products keyed by upsert key.
func (c *SupabaseClient) existingProductState(ctx context.Context, companyID string) (map[string]map[string]any, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, name, COALESCE(category,''), COALESCE(unit,''), COALESCE(price,0),
		       COALESCE(stock_qty,0), expiry_date, COALESCE(notes,''),
		       COALESCE(brand,''), COALESCE(generic_name,''), COALESCE(strength,''),
		       COALESCE(dosage_form,''), COALESCE(manufacturer,''), COALESCE(pack_size,''),
		       COALESCE(rx_required,false), COALESCE(product_type,'medicine'),
		       COALESCE(equipment_name,''), COALESCE(equipment_info,''),
		       COALESCE(origin_country,''), COALESCE(bulk_price,0),
		       COALESCE(bulk_min_qty,0), COALESCE(units_per_box,0),
		       COALESCE(boxes_per_carton,0), COALESCE(raw_text,'')
		  FROM medicines WHERE company_id = $1
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]map[string]any{}
	for rows.Next() {
		var (
			m        Medicine
			expiry   *time.Time
			rxNeeded bool
		)
		if err := rows.Scan(&m.ID, &m.Name, &m.Category, &m.Unit, &m.Price, &m.StockQty,
			&expiry, &m.Notes, &m.Brand, &m.GenericName, &m.Strength, &m.DosageForm,
			&m.Manufacturer, &m.PackSize, &rxNeeded, &m.ProductType,
			&m.EquipmentName, &m.EquipmentInfo, &m.OriginCountry, &m.BulkPrice,
			&m.BulkMinQty, &m.UnitsPerBox, &m.BoxesPerCarton, &m.RawText); err != nil {
			return nil, err
		}
		m.ExpiryDate = expiry
		m.RxRequired = rxNeeded

		key := NormalizeProductName(m.Name)
		if key == "" {
			continue
		}
		out[key] = productPayload(m)
	}
	return out, rows.Err()
}

// existingContactState loads an organisation's contacts keyed by normalised phone.
func (c *SupabaseClient) existingContactState(ctx context.Context, companyID string) (map[string]map[string]any, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, phone_number, COALESCE(name,''), COALESCE(company_name,''),
		       COALESCE(region,''), tags, COALESCE(tier,''), opt_in
		  FROM buyers WHERE company_id = $1
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]map[string]any{}
	for rows.Next() {
		var b Buyer
		if err := rows.Scan(&b.ID, &b.Phone, &b.Name, &b.CompanyName, &b.Region,
			&b.Tags, &b.Tier, &b.OptIn); err != nil {
			return nil, err
		}
		key := NormalizeShortID(b.Phone)
		if key == "" {
			continue
		}
		out[key] = contactPayload(b)
	}
	return out, rows.Err()
}

func productPayload(m Medicine) map[string]any {
	p := map[string]any{
		"name":         m.Name,
		"category":     m.Category,
		"unit":         m.Unit,
		"price":        m.Price,
		"stock_qty":    m.StockQty,
		"notes":        m.Notes,
		"brand":        m.Brand,
		"generic_name": m.GenericName,
		"strength":     m.Strength,
		"dosage_form":  m.DosageForm,
		"manufacturer": m.Manufacturer,
		"pack_size":    m.PackSize,
		"rx_required":  m.RxRequired,

		"product_type":     m.ProductType,
		"equipment_name":   m.EquipmentName,
		"equipment_info":   m.EquipmentInfo,
		"origin_country":   m.OriginCountry,
		"bulk_price":       m.BulkPrice,
		"bulk_min_qty":     m.BulkMinQty,
		"units_per_box":    m.UnitsPerBox,
		"boxes_per_carton": m.BoxesPerCarton,
		"raw_text":         m.RawText,
	}
	if m.ExpiryDate != nil {
		p["expiry_date"] = m.ExpiryDate.Format("2006-01-02")
	} else {
		p["expiry_date"] = nil
	}
	if len(m.Fields) > 0 {
		p["__fields"] = m.Fields
	}
	return p
}

func suppliedProductFields(payload map[string]any) map[string]bool {
	raw, ok := payload["__fields"]
	if !ok {
		return nil
	}
	out := map[string]bool{}
	switch fields := raw.(type) {
	case map[string]bool:
		for key, present := range fields {
			if present {
				out[key] = true
			}
		}
	case map[string]any:
		for key, value := range fields {
			if present, ok := value.(bool); ok && present {
				out[key] = true
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func contactPayload(b Buyer) map[string]any {
	return map[string]any{
		"phone_number": b.Phone,
		"name":         b.Name,
		"company_name": b.CompanyName,
		"region":       b.Region,
		"tags":         b.Tags,
		"tier":         b.Tier,
		// opt_in is carried separately: see applyContactRow for why a file must
		// not be able to re-enable a contact who opted out.
		"opt_in": b.OptIn,
	}
}

// productPayloadEqual compares a staged payload against the stored one.
//
// Numbers arrive as float64 from JSON and as float64 from the database, so they
// compare directly; strings are compared after trimming so a trailing space in a
// spreadsheet cell does not read as a change.
func productPayloadEqual(stored, incoming map[string]any) bool {
	fields := suppliedProductFields(incoming)
	supplied := func(key string) bool {
		return fields == nil || fields[key]
	}

	for _, key := range []string{"name", "category", "unit", "notes", "brand",
		"generic_name", "strength", "dosage_form", "manufacturer", "pack_size",
		"product_type", "equipment_name", "equipment_info", "origin_country"} {
		if !supplied(key) {
			continue
		}
		if normaliseScalar(stored[key]) != normaliseScalar(incoming[key]) {
			return false
		}
	}
	for _, key := range []string{"price", "stock_qty", "bulk_price", "bulk_min_qty",
		"units_per_box", "boxes_per_carton"} {
		if !supplied(key) {
			continue
		}
		if !equalNumber(stored[key], incoming[key]) {
			return false
		}
	}
	if supplied("rx_required") &&
		!strings.EqualFold(normaliseScalar(stored["rx_required"]), normaliseScalar(incoming["rx_required"])) {
		return false
	}
	if supplied("expiry_date") &&
		normaliseScalar(stored["expiry_date"]) != normaliseScalar(incoming["expiry_date"]) {
		return false
	}
	if incomingRaw := rawStringOf(incoming["raw_text"]); strings.TrimSpace(incomingRaw) != "" {
		return rawStringOf(stored["raw_text"]) == incomingRaw
	}
	return true
}

func contactPayloadEqual(stored, incoming map[string]any) bool {
	for _, key := range []string{"phone_number", "name", "company_name", "region", "tier"} {
		if normaliseScalar(stored[key]) != normaliseScalar(incoming[key]) {
			return false
		}
	}
	return jsonEqual(stored["tags"], incoming["tags"])
}

func normaliseScalar(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// equalNumber compares two values that may have arrived as different numeric
// types, which JSON and Postgres do not agree on.
func equalNumber(a, b any) bool {
	af, aok := toFloat(a)
	bf, bok := toFloat(b)
	if aok && bok {
		return af == bf
	}
	return normaliseScalar(a) == normaliseScalar(b)
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func jsonEqual(a, b any) bool {
	as, _ := json.Marshal(normaliseForCompare(a))
	bs, _ := json.Marshal(normaliseForCompare(b))
	return string(as) == string(bs)
}

// normaliseForCompare turns a decoded JSON value into a canonical form. A tag
// list stored as ["a","b"] and one supplied as a single string should compare
// equal, because a spreadsheet cell holds one string where the table holds an
// array.
func normaliseForCompare(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case []string:
		trimmed := make([]string, 0, len(t))
		for _, s := range t {
			trimmed = append(trimmed, strings.TrimSpace(s))
		}
		return trimmed
	case []any:
		trimmed := make([]string, 0, len(t))
		for _, item := range t {
			trimmed = append(trimmed, strings.TrimSpace(normaliseScalar(item)))
		}
		return trimmed
	case string:
		parts := strings.FieldsFunc(t, func(r rune) bool {
			return r == ';' || r == ',' || r == '|'
		})
		trimmed := make([]string, 0, len(parts))
		for _, p := range parts {
			trimmed = append(trimmed, strings.TrimSpace(p))
		}
		return trimmed
	default:
		return v
	}
}
