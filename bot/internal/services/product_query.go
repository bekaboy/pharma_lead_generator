package services

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ProductQuery describes a page of the catalogue.
//
// CompanyID empty means every organisation, which is what "which supplier
// stocks Paracetamol 500mg?" needs. The remaining fields are the catalogue
// filter chips.
//
// WorkspaceID scopes the query to one admin's tenant. Every admin handler
// must set this; an empty value is treated as "no results" rather than
// "all workspaces" to fail closed on lookup errors.
type ProductQuery struct {
	WorkspaceID string
	Search      string
	CompanyID   string
	ProductIDs  []string
	Category    string
	DosageForm  string
	InStockOnly bool
	// ExpiringBefore selects stock expiring on or before this date, which is
	// how the expiry-clearance list finds what needs moving.
	ExpiringBefore *time.Time
	// MissingImageOnly is the bulk-attach worklist: at tens of thousands of
	// products it is not practical to add photos by hand, so the operator needs
	// to be handed exactly the rows that still lack one.
	MissingImageOnly bool
	ReviewStatus     string
	Offset           int
	Limit            int
}

// FindProducts returns one page of the catalogue matching the query, with the
// company name resolved in the same query.
//
// This replaces ListMedicines for browsing. That function had no LIMIT at all
// and ordered by name, so a single organisation with a few hundred products
// produced a message that exceeded Telegram's limit and failed to send.
func (c *SupabaseClient) FindProducts(ctx context.Context, q ProductQuery) (Page[MedicineListItem], error) {
	if strings.TrimSpace(q.WorkspaceID) == "" {
		return NewPage([]MedicineListItem{}, 0, q.Offset, q.Limit), nil
	}
	offset, limit := NormalizePage(q.Offset, q.Limit)

	where := []string{"1 = 1"}
	args := []any{}

	args = append(args, q.WorkspaceID)
	where = append(where, fmt.Sprintf("co.workspace_id = $%d", len(args)))

	if id := strings.TrimSpace(q.CompanyID); id != "" {
		args = append(args, id)
		where = append(where, fmt.Sprintf("m.company_id = $%d", len(args)))
	}
	if len(q.ProductIDs) > 0 {
		args = append(args, q.ProductIDs)
		where = append(where, fmt.Sprintf("m.id = ANY($%d)", len(args)))
	}
	if v := strings.TrimSpace(q.Category); v != "" {
		args = append(args, v)
		where = append(where, fmt.Sprintf("m.category = $%d", len(args)))
	}
	if v := strings.TrimSpace(q.DosageForm); v != "" {
		args = append(args, v)
		where = append(where, fmt.Sprintf("m.dosage_form = $%d", len(args)))
	}
	if v := strings.TrimSpace(q.ReviewStatus); v != "" {
		args = append(args, v)
		where = append(where, fmt.Sprintf("m.promotion_status = $%d", len(args)))
	}
	if q.InStockOnly {
		where = append(where, "m.stock_qty > 0")
	}
	if q.MissingImageOnly {
		where = append(where, "m.image_media_id IS NULL")
	}
	if q.ExpiringBefore != nil {
		args = append(args, q.ExpiringBefore.Format("2006-01-02"))
		where = append(where, fmt.Sprintf("m.expiry_date IS NOT NULL AND m.expiry_date <= $%d", len(args)))
	}

	// One trigram-indexed predicate across the name columns, so an operator can
	// search by whatever they remember: the brand on the box, the molecule, the
	// manufacturer, the equipment name, or the catalogue entry.
	if search := strings.TrimSpace(q.Search); search != "" {
		args = append(args, "%"+escapeLike(search)+"%")
		p := len(args)
		where = append(where, fmt.Sprintf(
			"(m.name ILIKE $%d ESCAPE '\\' OR m.brand ILIKE $%d ESCAPE '\\'"+
				" OR m.generic_name ILIKE $%d ESCAPE '\\' OR m.manufacturer ILIKE $%d ESCAPE '\\'"+
				" OR m.equipment_name ILIKE $%d ESCAPE '\\' OR m.equipment_info ILIKE $%d ESCAPE '\\'"+
				" OR m.raw_text ILIKE $%d ESCAPE '\\')",
			p, p, p, p, p, p, p))
	}

	clause := strings.Join(where, " AND ")

	var total int
	if err := c.pool.QueryRow(ctx,
		`SELECT count(*) FROM medicines m
		   JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		  WHERE `+clause, args...,
	).Scan(&total); err != nil {
		return Page[MedicineListItem]{}, err
	}
	if total == 0 {
		return NewPage([]MedicineListItem{}, 0, offset, limit), nil
	}

	args = append(args, limit, offset)
	query := `
		SELECT` + medicineColumns + `
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		 WHERE ` + clause + `
		 ORDER BY co.name, m.name
		 LIMIT $` + fmt.Sprint(len(args)-1) + ` OFFSET $` + fmt.Sprint(len(args))

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return Page[MedicineListItem]{}, err
	}
	defer rows.Close()

	out := []MedicineListItem{}
	for rows.Next() {
		m, err := scanMedicine(rows)
		if err != nil {
			return Page[MedicineListItem]{}, err
		}
		out = append(out, *m)
	}
	if err := rows.Err(); err != nil {
		return Page[MedicineListItem]{}, err
	}
	return NewPage(out, total, offset, limit), nil
}

type ProductSearchResult struct {
	MedicineListItem
	RawText   string  `json:"raw_text,omitempty"`
	MatchKind string  `json:"match_kind"`
	Score     float64 `json:"score"`
}

func (c *SupabaseClient) SearchProducts(ctx context.Context, workspaceID, query string, offset, limit int) (Page[ProductSearchResult], error) {
	query = strings.TrimSpace(query)
	if query == "" || strings.TrimSpace(workspaceID) == "" {
		return NewPage([]ProductSearchResult{}, 0, offset, limit), nil
	}

	page, err := c.FindProducts(ctx, ProductQuery{WorkspaceID: workspaceID, Search: query, Offset: offset, Limit: limit})
	if err != nil {
		return Page[ProductSearchResult]{}, err
	}
	if !page.Empty() {
		results, err := c.productSearchResults(ctx, page.Items, "exact", nil)
		if err != nil {
			return Page[ProductSearchResult]{}, err
		}
		return NewPage(results, page.Total, page.Offset, page.Limit), nil
	}
	if offset > 0 || len([]rune(query)) < 3 {
		return NewPage([]ProductSearchResult{}, page.Total, page.Offset, page.Limit), nil
	}

	scores, err := c.closestProductScores(ctx, workspaceID, query, 8)
	if err != nil {
		return Page[ProductSearchResult]{}, err
	}
	if len(scores) == 0 {
		return NewPage([]ProductSearchResult{}, 0, 0, 8), nil
	}

	ids := make([]string, 0, len(scores))
	for _, hit := range scores {
		ids = append(ids, hit.id)
	}
	page, err = c.FindProducts(ctx, ProductQuery{ProductIDs: ids, Limit: len(ids)})
	if err != nil {
		return Page[ProductSearchResult]{}, err
	}
	results, err := c.productSearchResults(ctx, page.Items, "closest", scores)
	if err != nil {
		return Page[ProductSearchResult]{}, err
	}
	return NewPage(results, len(results), 0, 8), nil
}

type productScore struct {
	id    string
	score float64
}

func (c *SupabaseClient) closestProductScores(ctx context.Context, workspaceID, query string, limit int) ([]productScore, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, nil
	}
	rows, err := c.pool.Query(ctx, `
		SELECT m.id,
		       GREATEST(
		         similarity(m.name, $1),
		         similarity(COALESCE(m.brand,''), $1),
		         similarity(COALESCE(m.generic_name,''), $1),
		         similarity(COALESCE(m.equipment_info,''), $1),
		         similarity(COALESCE(m.raw_text,''), $1)
		       ) AS score
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		 WHERE co.workspace_id = $4
		   AND (similarity(m.name, $1) >= $2
		        OR similarity(COALESCE(m.brand,''), $1) >= $2
		        OR similarity(COALESCE(m.generic_name,''), $1) >= $2
		        OR similarity(COALESCE(m.equipment_info,''), $1) >= $2
		        OR similarity(COALESCE(m.raw_text,''), $1) >= $2)
		 ORDER BY score DESC, m.name
		 LIMIT $3
	`, query, 0.15, limit, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []productScore
	for rows.Next() {
		var hit productScore
		if err := rows.Scan(&hit.id, &hit.score); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	return out, rows.Err()
}

func (c *SupabaseClient) productSearchResults(ctx context.Context, items []MedicineListItem, kind string, scores []productScore) ([]ProductSearchResult, error) {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	raws, err := c.RawTextsForProducts(ctx, ids)
	if err != nil {
		return nil, err
	}

	scoreByID := make(map[string]float64, len(scores))
	for _, hit := range scores {
		scoreByID[hit.id] = hit.score
	}

	out := make([]ProductSearchResult, 0, len(items))
	for _, item := range items {
		score := 1.0
		if kind == "closest" {
			score = scoreByID[item.ID]
		}
		out = append(out, ProductSearchResult{
			MedicineListItem: item,
			RawText:          raws[item.ID],
			MatchKind:        kind,
			Score:            score,
		})
	}
	if kind == "closest" {
		sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	}
	return out, nil
}

func (c *SupabaseClient) ProductRawText(ctx context.Context, productID string) (string, error) {
	var raw string
	err := c.pool.QueryRow(ctx, `
		SELECT COALESCE(raw_text, '') FROM medicines WHERE id = $1
	`, productID).Scan(&raw)
	if errors.Is(err, errNoRowsSentinel) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return raw, nil
}

func (c *SupabaseClient) RawTextsForProducts(ctx context.Context, productIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(productIDs))
	if len(productIDs) == 0 {
		return out, nil
	}
	rows, err := c.pool.Query(ctx, `
		SELECT id, COALESCE(raw_text, '') FROM medicines WHERE id = ANY($1)
	`, productIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		out[id] = raw
	}
	return out, rows.Err()
}

// ProductByShortID resolves a product from the short id used in callback_data.
func (c *SupabaseClient) ProductByShortID(ctx context.Context, workspaceID, shortID string) (*MedicineListItem, error) {
	normalized := NormalizeShortID(shortID)
	if err := ValidateShortID(normalized); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrWorkspaceRequired
	}

	return scanMedicine(c.pool.QueryRow(ctx, `
		SELECT`+medicineColumns+`
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		 WHERE m.short_id = $1 AND co.workspace_id = $2
	`, normalized, workspaceID))
}
