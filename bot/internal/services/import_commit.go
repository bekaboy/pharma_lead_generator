package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Applying and undoing a staged import.
//
// Commit and rollback are both single transactions. A partially applied import is
// worse than a failed one: the catalogue would be left in a state matching
// neither the old file nor the new one.

// ImportResult summarises what an apply did.
type ImportResult struct {
	Added     int
	Updated   int
	Unchanged int
	Errors    int
	Skipped   int
}

// CommitImport applies a staged batch.
//
// Rows that could not be applied are skipped and counted rather than aborting
// the whole batch: a single malformed row should not cost the operator the other
// four hundred. The count is returned so it can be reported honestly.
func (c *SupabaseClient) CommitImport(ctx context.Context, batchID string, byAdmin int64) (*ImportResult, error) {
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin commit: %w", err)
	}
	defer tx.Rollback(ctx)

	// The status is read inside the transaction, with the row locked, because
	// checking it outside left a window in which two commits of the same batch
	// both saw 'staged' and both applied every row: a second copy of each
	// product, and each contact applied twice.
	var companyID *string
	var kind, status string
	err = tx.QueryRow(ctx, `
		SELECT company_id, kind, status FROM import_batches WHERE id = $1 FOR UPDATE
	`, batchID).Scan(&companyID, &kind, &status)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read import batch: %w", err)
	}
	if status != "staged" {
		return nil, ErrImportNotStaged
	}
	if companyID == nil {
		return nil, fmt.Errorf("that import is not attached to an organisation")
	}

	rows, err := c.importRowsIn(ctx, tx, batchID, "", 0, 0)
	if err != nil {
		return nil, err
	}

	result := &ImportResult{}
	for i := range rows {
		row := rows[i]
		// An errored row was never appliable; a report at commit time would be
		// a surprise, and it was already shown in the preview.
		if row.Action == ImportError {
			result.Errors++
			continue
		}
		if row.Action == ImportUnchanged {
			result.Unchanged++
			continue
		}

		var applyErr error
		switch kind {
		case ImportProducts:
			applyErr = applyProductRow(ctx, tx, *companyID, row)
		case ImportContacts:
			applyErr = applyContactRow(ctx, tx, *companyID, row)
		default:
			applyErr = fmt.Errorf("unknown import kind %q", kind)
		}

		if applyErr != nil {
			// Logged rather than swallowed: a row that looked applicable and
			// was not is worth knowing about, and silently dropping it is how a
			// catalogue ends up quietly wrong.
			log.Printf("import %s: row %d (%s) could not be applied: %v",
				ShortID(batchID), row.RowNumber, row.Key, applyErr)
			result.Skipped++
			continue
		}

		if row.Action == ImportNew {
			result.Added++
		} else {
			result.Updated++
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE import_batches SET status = 'committed', committed_at = now() WHERE id = $1
	`, batchID); err != nil {
		return nil, fmt.Errorf("mark batch committed: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit import: %w", err)
	}

	c.audit(ctx, byAdmin, "import.commit", "import_batches", batchID, map[string]any{
		"kind": kind, "added": result.Added, "updated": result.Updated,
		"unchanged": result.Unchanged, "skipped": result.Skipped,
	})
	return result, nil
}

// applyProductRow inserts or updates one product from a staged payload.
func applyProductRow(ctx context.Context, tx txRunner, companyID string, row ImportRow) error {
	productType := stringOf(row.Payload["product_type"])
	if !ValidProductType(productType) || productType == "" {
		productType = ProductTypeMedicine
	}

	if row.Action == ImportNew {
		_, err := tx.Exec(ctx, `
			INSERT INTO medicines (
			  company_id, name, normalised_name, category, unit, price, stock_qty,
			  expiry_date, notes, brand, generic_name, strength, dosage_form,
				  manufacturer, pack_size, rx_required, stock_updated_at,
				  product_type, equipment_name, equipment_info, origin_country,
				  bulk_price, bulk_min_qty, units_per_box, boxes_per_carton,
				  raw_text
				) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16, now(),
				          $17,$18,$19,$20,$21,$22,$23,$24,$25)
			`, companyID, stringOf(row.Payload["name"]), row.Key,
			stringOf(row.Payload["category"]), stringOf(row.Payload["unit"]),
			floatOf(row.Payload["price"]), intOf(row.Payload["stock_qty"]),
			dateOf(row.Payload["expiry_date"]), stringOf(row.Payload["notes"]),
			stringOf(row.Payload["brand"]), stringOf(row.Payload["generic_name"]),
			stringOf(row.Payload["strength"]), stringOf(row.Payload["dosage_form"]),
			stringOf(row.Payload["manufacturer"]), stringOf(row.Payload["pack_size"]),
			boolOf(row.Payload["rx_required"]),
			productType, stringOf(row.Payload["equipment_name"]),
			stringOf(row.Payload["equipment_info"]), stringOf(row.Payload["origin_country"]),
			floatOf(row.Payload["bulk_price"]), intOf(row.Payload["bulk_min_qty"]),
			intOf(row.Payload["units_per_box"]), intOf(row.Payload["boxes_per_carton"]),
			rawStringOf(row.Payload["raw_text"]))
		return err
	}

	// The update is keyed on the upsert key rather than the staged row id,
	// because the snapshot stored the values, not the identity. A product whose
	// name changed between staging and committing still lands correctly.
	fields := suppliedProductFields(row.Payload)
	sets := []string{"normalised_name = $2"}
	args := []any{companyID, row.Key}
	add := func(column string, value any) {
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s = $%d", column, len(args)))
	}

	if fields == nil || fields["name"] {
		add("name", stringOf(row.Payload["name"]))
	}
	for _, column := range productUpdateColumns {
		if fields != nil && !fields[column.field] {
			continue
		}
		add(column.column, productUpdateValue(column.field, row.Payload))
	}
	if fields == nil || fields["stock_qty"] {
		sets = append(sets, "stock_updated_at = now()")
	}
	if raw := rawStringOf(row.Payload["raw_text"]); raw != "" {
		add("raw_text", raw)
	}

	query := "UPDATE medicines SET " + strings.Join(sets, ", ") +
		" WHERE company_id = $1 AND normalised_name = $2"
	_, err := tx.Exec(ctx, query, args...)
	return err
}

type productUpdateColumn struct {
	field  string
	column string
}

var productUpdateColumns = []productUpdateColumn{
	{"category", "category"},
	{"unit", "unit"},
	{"price", "price"},
	{"stock_qty", "stock_qty"},
	{"expiry_date", "expiry_date"},
	{"notes", "notes"},
	{"brand", "brand"},
	{"generic_name", "generic_name"},
	{"strength", "strength"},
	{"dosage_form", "dosage_form"},
	{"manufacturer", "manufacturer"},
	{"pack_size", "pack_size"},
	{"rx_required", "rx_required"},
	{"product_type", "product_type"},
	{"equipment_name", "equipment_name"},
	{"equipment_info", "equipment_info"},
	{"origin_country", "origin_country"},
	{"bulk_price", "bulk_price"},
	{"bulk_min_qty", "bulk_min_qty"},
	{"units_per_box", "units_per_box"},
	{"boxes_per_carton", "boxes_per_carton"},
}

func productUpdateValue(field string, payload map[string]any) any {
	switch field {
	case "price", "bulk_price":
		return floatOf(payload[field])
	case "stock_qty", "bulk_min_qty", "units_per_box", "boxes_per_carton":
		return intOf(payload[field])
	case "rx_required":
		return boolOf(payload[field])
	case "expiry_date":
		return dateOf(payload[field])
	case "product_type":
		productType := strings.ToLower(strings.TrimSpace(stringOf(payload[field])))
		if !ValidProductType(productType) || productType == "" {
			return ProductTypeMedicine
		}
		return productType
	default:
		return stringOf(payload[field])
	}
}

// applyContactRow inserts or updates one contact from a staged payload.
//
// opt_in is deliberately not taken from the file. A contact who replied STOP has
// opted out; re-uploading a contact list whose opt_in column says "true" would
// silently put them back into the next send. Consent is only ever changed
// by the contact, or by an explicit admin action, never by a file.
func applyContactRow(ctx context.Context, tx txRunner, companyID string, row ImportRow) error {
	if row.Action == ImportNew {
		_, err := tx.Exec(ctx, `
			INSERT INTO buyers (company_id, phone_number, name, company_name, region, tags, tier, opt_in)
			VALUES ($1,$2,$3,$4,$5,$6,$7,true)
		`, companyID, stringOf(row.Payload["phone_number"]), stringOf(row.Payload["name"]),
			stringOf(row.Payload["company_name"]), stringOf(row.Payload["region"]),
			tagsOf(row.Payload["tags"]), stringOf(row.Payload["tier"]))
		return err
	}

	_, err := tx.Exec(ctx, `
		UPDATE buyers
		   SET name = $3, company_name = $4, region = $5, tags = $6, tier = $7
		 WHERE company_id = $1 AND phone_number = $2
	`, companyID, stringOf(row.Payload["phone_number"]), stringOf(row.Payload["name"]),
		stringOf(row.Payload["company_name"]), stringOf(row.Payload["region"]),
		tagsOf(row.Payload["tags"]), stringOf(row.Payload["tier"]))
	return err
}

// RollbackImport undoes a committed batch using the snapshot taken at staging.
//
// An inserted row is deleted, and an updated row is restored to the value it
// held before the import. This is the reason staging records "previous": without
// it the only remedy for a bad import is a database restore.
func (c *SupabaseClient) RollbackImport(ctx context.Context, batchID string, byAdmin int64) (*ImportResult, error) {
	batch, err := c.ImportBatchByID(ctx, batchID)
	if err != nil {
		return nil, err
	}
	if batch.Status != "committed" {
		return nil, fmt.Errorf("only a committed import can be rolled back")
	}
	if batch.CompanyID == nil {
		return nil, fmt.Errorf("that import is not attached to an organisation")
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin rollback: %w", err)
	}
	defer tx.Rollback(ctx)

	rows, err := c.importRowsIn(ctx, tx, batchID, "", 0, 0)
	if err != nil {
		return nil, err
	}

	result := &ImportResult{}
	for i := range rows {
		row := rows[i]

		switch row.Action {
		case ImportNew:
			// Delete what the import created.
			if err := deleteImportedRow(ctx, tx, *batch.CompanyID, batch.Kind, row); err != nil {
				log.Printf("import %s rollback: could not delete %s: %v", ShortID(batchID), row.Key, err)
				result.Skipped++
				continue
			}
			result.Added++

		case ImportUpdated:
			// Restore the value held before the import.
			if row.Previous == nil {
				// The snapshot is missing, so the previous value cannot be known.
				// Refusing is correct: guessing would be worse than not rolling back.
				log.Printf("import %s rollback: no snapshot for %s, leaving it as is", ShortID(batchID), row.Key)
				result.Skipped++
				continue
			}
			if err := restoreImportedRow(ctx, tx, *batch.CompanyID, batch.Kind, row); err != nil {
				log.Printf("import %s rollback: could not restore %s: %v", ShortID(batchID), row.Key, err)
				result.Skipped++
				continue
			}
			result.Updated++

		default:
			result.Unchanged++
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE import_batches SET status = 'discarded' WHERE id = $1
	`, batchID); err != nil {
		return nil, fmt.Errorf("mark batch rolled back: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit rollback: %w", err)
	}

	c.audit(ctx, byAdmin, "import.rollback", "import_batches", batchID, map[string]any{
		"kind": batch.Kind, "removed": result.Added, "restored": result.Updated,
		"skipped": result.Skipped,
	})
	return result, nil
}

func deleteImportedRow(ctx context.Context, tx txRunner, companyID, kind string, row ImportRow) error {
	switch kind {
	case ImportProducts:
		_, err := tx.Exec(ctx,
			`DELETE FROM medicines WHERE company_id = $1 AND normalised_name = $2`, companyID, row.Key)
		return err
	case ImportContacts:
		_, err := tx.Exec(ctx,
			`DELETE FROM buyers WHERE company_id = $1 AND phone_number = $2`,
			companyID, stringOf(row.Payload["phone_number"]))
		return err
	default:
		return fmt.Errorf("unknown import kind %q", kind)
	}
}

func restoreImportedRow(ctx context.Context, tx txRunner, companyID, kind string, row ImportRow) error {
	switch kind {
	case ImportProducts:
		// A snapshot taken before migration 016 has no product_type. Restoring
		// it must not try to write an empty string into the CHECK constraint.
		productType := stringOf(row.Previous["product_type"])
		if !ValidProductType(productType) || productType == "" {
			productType = ProductTypeMedicine
		}
		_, err := tx.Exec(ctx, `
			UPDATE medicines
			   SET name = $3, category = $4, unit = $5, price = $6, stock_qty = $7,
			       expiry_date = $8, notes = $9, brand = $10, generic_name = $11,
			       strength = $12, dosage_form = $13, manufacturer = $14, pack_size = $15,
				       rx_required = $16, product_type = $17, equipment_name = $18,
				       equipment_info = $19, origin_country = $20, bulk_price = $21,
				       bulk_min_qty = $22, units_per_box = $23, boxes_per_carton = $24,
				       raw_text = $25
				 WHERE company_id = $1 AND normalised_name = $2
			`, companyID, row.Key,
			stringOf(row.Previous["name"]), stringOf(row.Previous["category"]),
			stringOf(row.Previous["unit"]), floatOf(row.Previous["price"]),
			intOf(row.Previous["stock_qty"]), dateOf(row.Previous["expiry_date"]),
			stringOf(row.Previous["notes"]), stringOf(row.Previous["brand"]),
			stringOf(row.Previous["generic_name"]), stringOf(row.Previous["strength"]),
			stringOf(row.Previous["dosage_form"]), stringOf(row.Previous["manufacturer"]),
			stringOf(row.Previous["pack_size"]), boolOf(row.Previous["rx_required"]),
			productType, stringOf(row.Previous["equipment_name"]),
			stringOf(row.Previous["equipment_info"]), stringOf(row.Previous["origin_country"]),
			floatOf(row.Previous["bulk_price"]), intOf(row.Previous["bulk_min_qty"]),
			intOf(row.Previous["units_per_box"]), intOf(row.Previous["boxes_per_carton"]),
			rawStringOf(row.Previous["raw_text"]))
		return err
	case ImportContacts:
		_, err := tx.Exec(ctx, `
			UPDATE buyers
			   SET name = $3, company_name = $4, region = $5, tags = $6, tier = $7
			 WHERE company_id = $1 AND phone_number = $2
		`, companyID, stringOf(row.Previous["phone_number"]), stringOf(row.Previous["name"]),
			stringOf(row.Previous["company_name"]), stringOf(row.Previous["region"]),
			tagsOf(row.Previous["tags"]), stringOf(row.Previous["tier"]))
		return err
	default:
		return fmt.Errorf("unknown import kind %q", kind)
	}
}

// txRunner is the subset of pgx shared by *pgxpool.Pool and pgx.Tx, so the
// apply helpers work inside a transaction and outside one alike.
type txRunner interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (c *SupabaseClient) importRowsIn(ctx context.Context, tx txRunner, batchID, action string, limit, offset int) ([]ImportRow, error) {
	query := `
		SELECT id, batch_id, row_number, key, action, payload, previous, error
		  FROM import_batch_rows WHERE batch_id = $1`
	args := []any{batchID}
	if action != "" {
		args = append(args, action)
		query += fmt.Sprintf(" AND action = $%d", len(args))
	}
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		args = append(args, limit, offset)
	}
	query += " ORDER BY row_number"

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ImportRow{}
	for rows.Next() {
		var r ImportRow
		var payload, previous []byte
		if err := rows.Scan(&r.ID, &r.BatchID, &r.RowNumber, &r.Key, &r.Action,
			&payload, &previous, &r.Error); err != nil {
			return nil, err
		}
		r.Payload = decodeJSONMap(payload)
		r.Previous = decodeJSONMap(previous)
		out = append(out, r)
	}
	return out, rows.Err()
}

// buyerWriteColumns are the contact fields a staged row may set. They are named
// here so a test can assert the importer and the schema agree: company_name and
// tier were written for the life of the project against columns that did not
// exist, so every contacts import failed at the database.
var buyerWriteColumns = []string{"name", "company_name", "region", "tags", "tier"}
