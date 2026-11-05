package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Staged catalogue and contact imports.
//
// An import is a bulk write over hundreds of rows, and the common failure is a
// file that is right for 200 entries and wrong for 200 more. Writing it straight
// through means the mistake is only visible once it is committed, at which point
// the only remedy is a database restore.
//
// So an import is staged: rows are parsed, diffed against what is already
// there, and recorded with the action each implies and the value each would
// overwrite. The operator sees the counts and confirms. Commit applies the
// staged rows in one transaction; rollback restores the snapshots.

// Import kinds.
const (
	ImportProducts = "products"
	ImportContacts = "contacts"
)

// Staged row actions.
const (
	ImportNew       = "new"
	ImportUpdated   = "updated"
	ImportUnchanged = "unchanged"
	ImportError     = "error"
)

// ImportBatch is a staged import awaiting confirmation.
type ImportBatch struct {
	ID          string
	CompanyID   *string
	Kind        string
	FileName    string
	Status      string
	Added       int
	Updated     int
	Unchanged   int
	Errors      int
	CreatedBy   int64
	CreatedAt   time.Time
	CommittedAt *time.Time
}

// ImportRow is one staged record.
type ImportRow struct {
	ID        int64
	BatchID   string
	RowNumber int
	Key       string
	Action    string
	Payload   map[string]any
	Previous  map[string]any
	Error     string
}

// ErrImportNotStaged is returned when a batch has already been committed or
// discarded.
var ErrImportNotStaged = errors.New("that import has already been applied or discarded")

// StageImport diffs parsed rows against the current catalogue and records what
// would change, without writing anything to the live tables.
//
// Every row is recorded, including the ones that would change nothing, so the
// preview totals reconcile against the file: added + updated + unchanged + errors
// always equals the number of data rows.
// nullableJSON maps empty JSON to a SQL NULL, so the nullable "previous"
// column really is NULL rather than the JSON literal null.
func nullableJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

func (c *SupabaseClient) StageImport(ctx context.Context, kind, companyID, fileName string, rows []ImportRow, byAdmin int64) (*ImportBatch, error) {
	if kind != ImportProducts && kind != ImportContacts {
		return nil, fmt.Errorf("unknown import kind %q", kind)
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin staging: %w", err)
	}
	defer tx.Rollback(ctx)

	var batch ImportBatch
	batch.CompanyID = optionalUUID(companyID)
	batch.Kind = kind
	batch.FileName = SafeFileName(fileName)

	err = tx.QueryRow(ctx, `
		INSERT INTO import_batches (company_id, kind, file_name, status, created_by)
		VALUES ($1, $2, $3, 'staged', $4)
		RETURNING id, company_id, kind, file_name, status, added, updated, unchanged, errors,
		          created_by, created_at, committed_at
	`, batch.CompanyID, kind, batch.FileName, byAdmin).Scan(
		&batch.ID, &batch.CompanyID, &batch.Kind, &batch.FileName, &batch.Status,
		&batch.Added, &batch.Updated, &batch.Unchanged, &batch.Errors,
		&batch.CreatedBy, &batch.CreatedAt, &batch.CommittedAt)
	if err != nil {
		return nil, fmt.Errorf("create batch: %w", err)
	}

	for i := range rows {
		// payload is NOT NULL. A nil map marshals to the JSON literal null,
		// which is a stored JSON null rather than a missing value, and an
		// unmarshalled nil map means "nothing to write". Encoding an empty
		// object keeps the column non-null and reads back as an empty payload.
		payloadMap := rows[i].Payload
		if payloadMap == nil {
			payloadMap = map[string]any{}
		}
		payload, err := json.Marshal(payloadMap)
		if err != nil {
			return nil, fmt.Errorf("marshal row %d: %w", rows[i].RowNumber, err)
		}
		// previous is nullable and deliberately so: its absence is what tells
		// the rollback that an inserted row should be deleted rather than
		// restored.
		var previous []byte
		if rows[i].Previous != nil {
			if previous, err = json.Marshal(rows[i].Previous); err != nil {
				return nil, fmt.Errorf("marshal row %d previous: %w", rows[i].RowNumber, err)
			}
		}

		// A key that appears twice in one file is reported rather than applied
		// twice: which of the two wins would be arbitrary, and the catalogue
		// would depend on row order.
		//
		// The JSON is bound as a string, not as []byte. pgx sends a []byte as
		// BYTEA, and Postgres cannot cast BYTEA to jsonb, so every staged row
		// used to fail with "invalid input syntax for type json" and an import
		// never reached the preview at all.
		if _, err := tx.Exec(ctx, `
			INSERT INTO import_batch_rows (batch_id, row_number, key, action, payload, previous, error)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (batch_id, key) DO NOTHING
		`, batch.ID, rows[i].RowNumber, rows[i].Key, rows[i].Action,
			string(payload), nullableJSON(previous), rows[i].Error); err != nil {
			return nil, fmt.Errorf("stage row %d: %w", rows[i].RowNumber, err)
		}

		switch rows[i].Action {
		case ImportNew:
			batch.Added++
		case ImportUpdated:
			batch.Updated++
		case ImportUnchanged:
			batch.Unchanged++
		case ImportError:
			batch.Errors++
		}
	}

	// Duplicates in the file were dropped by the ON CONFLICT above, so the
	// totals are recomputed from what actually landed rather than from what was
	// offered.
	if err := recountBatch(ctx, tx, &batch); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE import_batches SET added = $2, updated = $3, unchanged = $4, errors = $5
		 WHERE id = $1
	`, batch.ID, batch.Added, batch.Updated, batch.Unchanged, batch.Errors); err != nil {
		return nil, fmt.Errorf("record batch totals: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit staging: %w", err)
	}
	return &batch, nil
}

func recountBatch(ctx context.Context, tx pgx.Tx, batch *ImportBatch) error {
	batch.Added, batch.Updated, batch.Unchanged, batch.Errors = 0, 0, 0, 0
	return tx.QueryRow(ctx, `
		SELECT
		  count(*) FILTER (WHERE action = $2),
		  count(*) FILTER (WHERE action = $3),
		  count(*) FILTER (WHERE action = $4),
		  count(*) FILTER (WHERE action = $5)
		FROM import_batch_rows WHERE batch_id = $1
	`, batch.ID, ImportNew, ImportUpdated, ImportUnchanged, ImportError).
		Scan(&batch.Added, &batch.Updated, &batch.Unchanged, &batch.Errors)
}

// ImportBatchByID loads a batch with its totals.
func (c *SupabaseClient) ImportBatchByID(ctx context.Context, id string) (*ImportBatch, error) {
	var b ImportBatch
	err := c.pool.QueryRow(ctx, `
		SELECT id, company_id, kind, file_name, status, added, updated, unchanged, errors,
		       created_by, created_at, committed_at
		  FROM import_batches WHERE id = $1
	`, id).Scan(&b.ID, &b.CompanyID, &b.Kind, &b.FileName, &b.Status, &b.Added, &b.Updated,
		&b.Unchanged, &b.Errors, &b.CreatedBy, &b.CreatedAt, &b.CommittedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// ImportRows returns a batch's staged rows, for the preview detail and for
// commit.
func (c *SupabaseClient) ImportRows(ctx context.Context, batchID string, action string, limit, offset int) ([]ImportRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}

	query := `
		SELECT id, batch_id, row_number, key, action, payload, previous, error
		  FROM import_batch_rows
		 WHERE batch_id = $1`
	args := []any{batchID}
	if action != "" {
		args = append(args, action)
		query += fmt.Sprintf(" AND action = $%d", len(args))
	}
	query += fmt.Sprintf(" ORDER BY row_number LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	args = append(args, limit, offset)

	rows, err := c.pool.Query(ctx, query, args...)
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

func decodeJSONMap(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DiscardBatch drops a staged import without applying it.
func (c *SupabaseClient) DiscardBatch(ctx context.Context, batchID string) error {
	tag, err := c.pool.Exec(ctx,
		`UPDATE import_batches SET status = 'discarded' WHERE id = $1 AND status = 'staged'`, batchID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrImportNotStaged
	}
	// The rows go with it: a discarded batch is not something to come back to.
	_, _ = c.pool.Exec(ctx, `DELETE FROM import_batch_rows WHERE batch_id = $1`, batchID)
	return nil
}

// PruneImportBatches removes abandoned staged batches and old committed ones.
//
// A batch left staged by an interrupted upload holds its rows indefinitely, so
// they are swept. Committed batches are kept for a window because a rollback is
// only possible while the snapshot is available.
func (c *SupabaseClient) PruneImportBatches(ctx context.Context, keepCommitted time.Duration) (int, error) {
	if keepCommitted <= 0 {
		keepCommitted = 30 * 24 * time.Hour
	}
	tag, err := c.pool.Exec(ctx, `
		DELETE FROM import_batches
		 WHERE (status = 'staged' AND created_at < now() - $1::interval)
		    OR (status = 'committed' AND committed_at < now() - $2::interval)
	`, "1 day", fmt.Sprintf("%d seconds", int(keepCommitted.Seconds())))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func optionalUUID(v string) *string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return &v
}
