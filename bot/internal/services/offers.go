package services

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Offer is the wholesaler-facing view of an approved importer product.
//
// It deliberately carries only what a buyer needs to decide whether to ask for
// a quote: what the product is, who supplies it, and the unit/bulk price. The
// importer's internal fields (stock, licence, submission history) are not part
// of this projection.
type Offer struct {
	MedicineID     string
	Name           string
	CompanyName    string
	CompanyID      string
	ProductType    string
	Brand          string
	GenericName    string
	Strength       string
	Price          float64
	BulkPrice      float64
	UnitsPerBox    int
	BoxesPerCarton int
	UpdatedAt      time.Time
}

// Promoter is one importer that currently has something worth advertising.
type Promoter struct {
	CompanyID string
	Name      string
	Approved  int
}

// ListOffers returns the most recently updated approved products from importers
// whose promotions are not paused.
//
// Approval is the only gate: a draft, submitted or rejected product is never
// advertised, and a paused importer's catalogue disappears from the buyer view
// without any status being mutated.
func (c *SupabaseClient) ListOffers(ctx context.Context, workspaceID string, limit int) ([]Offer, error) {
	return c.ListApprovedOffers(ctx, workspaceID, "", limit)
}

// ListApprovedOffers lists approved products, optionally scoped to one importer.
// An empty companyID means every importer.
func (c *SupabaseClient) ListApprovedOffers(ctx context.Context, workspaceID, companyID string, limit int) ([]Offer, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrWorkspaceRequired
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	const projection = `
		SELECT m.id::text, m.name, co.name, co.id::text, m.product_type,
		       COALESCE(m.brand,''), COALESCE(m.generic_name,''), COALESCE(m.strength,''),
		       COALESCE(m.price, 0)::float8, COALESCE(m.bulk_price, 0)::float8,
		       m.units_per_box, m.boxes_per_carton, m.updated_at
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		 WHERE co.workspace_id = $1
		   AND co.org_type = 'import'
		   AND co.promotions_paused = false
		   AND m.promotion_status = $2`

	var (
		rows pgx.Rows
		err  error
	)
	if companyID == "" {
		rows, err = c.pool.Query(ctx, projection+`
		 ORDER BY m.updated_at DESC
		 LIMIT $3`, workspaceID, PromotionApproved, limit)
	} else {
		rows, err = c.pool.Query(ctx, projection+`
		   AND co.id = $3
		 ORDER BY m.updated_at DESC
		 LIMIT $4`, workspaceID, PromotionApproved, companyID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var offers []Offer
	for rows.Next() {
		var o Offer
		if err := rows.Scan(&o.MedicineID, &o.Name, &o.CompanyName, &o.CompanyID, &o.ProductType,
			&o.Brand, &o.GenericName, &o.Strength,
			&o.Price, &o.BulkPrice, &o.UnitsPerBox, &o.BoxesPerCarton, &o.UpdatedAt); err != nil {
			return nil, err
		}
		offers = append(offers, o)
	}
	return offers, rows.Err()
}

// ListPromoters returns importers with at least one approved product, for the
// channel composer's first step. An importer with nothing approved is omitted
// because selecting it could only lead to an empty post.
func (c *SupabaseClient) ListPromoters(ctx context.Context, workspaceID string) ([]Promoter, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrWorkspaceRequired
	}
	rows, err := c.pool.Query(ctx, `
		SELECT co.id::text, co.name, count(*)::int
		  FROM companies co
		  JOIN medicines m ON m.company_id = co.id
		 WHERE co.deleted_at IS NULL
		   AND co.workspace_id = $1
		   AND co.org_type = 'import'
		   AND co.promotions_paused = false
		   AND m.promotion_status = $2
		 GROUP BY co.id, co.name
		 ORDER BY co.name
		 LIMIT 50
	`, workspaceID, PromotionApproved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Promoter
	for rows.Next() {
		var p Promoter
		if err := rows.Scan(&p.CompanyID, &p.Name, &p.Approved); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// FirstCompanyID returns the oldest active organisation, used as the channel
// owner when SENDER_ORG_ID is not configured. A fresh install has exactly one
// organisation, and it is the operator's own.
func (c *SupabaseClient) FirstCompanyID(ctx context.Context, workspaceID string) (string, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return "", ErrWorkspaceRequired
	}
	var id string
	err := c.pool.QueryRow(ctx, `
		SELECT id::text
		  FROM companies
		 WHERE deleted_at IS NULL AND workspace_id = $1
		 ORDER BY created_at ASC
		 LIMIT 1
	`, workspaceID).Scan(&id)
	if errors.Is(err, errNoRowsSentinel) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// SenderCompanyID picks the channel owner when SENDER_ORG_ID is unset: the
// non-wholesaler organisation with the most opted-in contacts. The oldest
// organisation is a poor proxy on a real install, where the first row is often
// a branch with no audience.
func (c *SupabaseClient) SenderCompanyID(ctx context.Context, workspaceID string) (string, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return "", ErrWorkspaceRequired
	}
	var id string
	err := c.pool.QueryRow(ctx, `
		SELECT c.id::text
		  FROM companies c
		  LEFT JOIN buyers b ON b.company_id = c.id AND b.opt_in = true
		 WHERE c.deleted_at IS NULL
		   AND c.workspace_id = $1
		   AND COALESCE(c.org_type, '') IN ('', 'distributor')
		 GROUP BY c.id, c.created_at
		 ORDER BY count(b.id) DESC, c.created_at ASC
		 LIMIT 1
	`, workspaceID).Scan(&id)
	if errors.Is(err, errNoRowsSentinel) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// ValidSenderOrgType reports whether an organisation may own channel posts.
// Wholesalers are recipients, and importers supply the products; the sending
// side belongs to the operator (empty type on fresh installs) or a distributor.
func ValidSenderOrgType(orgType string) bool {
	switch orgType {
	case "", OrgTypeDistributor:
		return true
	default:
		return false
	}
}

// ===================== Channel Post Extensions =====================

// OfferGroup is a group of offers for channel posting.
type OfferGroup struct {
	GroupKey   string
	GroupLabel string
	Offers     []Offer
}

// ChannelInventoryFilter defines inventory-aware filtering for channel posts.
type ChannelInventoryFilter struct {
	MinStock          int  // minimum stock to include
	ShowStockLevel    bool // show stock badges in output
	HideOutOfStock    bool // exclude products with stock <= 0
	ShowExpiryAlert   bool // show expiry warnings
	ExpiryWarningDays int  // days before expiry to show alert
}

// ChannelGroupingConfig defines how to group products for channel posts.
type ChannelGroupingConfig struct {
	ByField     string // "category", "manufacturer", "dosage_form", "rx_required", "product_type"
	SortBy      string // "price_asc", "price_desc", "name", "updated_at"
	MaxPerGroup int    // max items per group (0 = no limit)
	ShowHeaders bool   // show group headers
	HeaderFmt   string // template for group header
}

// GroupedOffersResult contains grouped offers for channel posting.
type GroupedOffersResult struct {
	Groups []OfferGroup
	Total  int
}

// groupedOfferColumns is the projection for ListApprovedOffersGrouped. It is a
// package-level constant so the catalogue projection test can assert it keeps
// the pharmaceutical detail that channel posts render.
const groupedOfferColumns = `m.id::text, m.name, co.name, co.id::text, m.product_type,
		COALESCE(m.brand,''), COALESCE(m.generic_name,''), COALESCE(m.strength,''),
		COALESCE(m.price, 0)::float8, COALESCE(m.bulk_price, 0)::float8,
		m.units_per_box, m.boxes_per_carton,
		m.category, m.manufacturer, m.dosage_form, m.rx_required,
		m.stock_qty, m.expiry_date, m.updated_at`

// ListApprovedOffersGrouped returns approved products grouped by a field for channel posting.
func (c *SupabaseClient) ListApprovedOffersGrouped(ctx context.Context, workspaceID, companyID string, limit int, grouping ChannelGroupingConfig, inventory ChannelInventoryFilter) (GroupedOffersResult, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return GroupedOffersResult{}, ErrWorkspaceRequired
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	// Validate grouping field
	validFields := map[string]string{
		"category":     "m.category",
		"manufacturer": "m.manufacturer",
		"dosage_form":  "m.dosage_form",
		"rx_required":  "CASE WHEN m.rx_required THEN 'Rx' ELSE 'OTC' END",
		"product_type": "m.product_type",
	}
	groupCol, ok := validFields[grouping.ByField]
	if !ok {
		groupCol = "m.category"
		grouping.ByField = "category"
	}

	// Build sort clause
	sortClause := "m.name"
	switch grouping.SortBy {
	case "price_asc":
		sortClause = "m.price ASC, m.name"
	case "price_desc":
		sortClause = "m.price DESC, m.name"
	case "updated_at":
		sortClause = "m.updated_at DESC, m.name"
	}

	// Build WHERE clauses
	where := []string{
		"co.workspace_id = $1",
		"co.org_type = 'import'",
		"co.promotions_paused = false",
		"m.promotion_status = $2",
	}
	args := []any{workspaceID, PromotionApproved}
	argIdx := 3

	if companyID != "" {
		where = append(where, fmt.Sprintf("co.id = $%d", argIdx))
		args = append(args, companyID)
		argIdx++
	}

	// Inventory filters
	if inventory.MinStock > 0 {
		where = append(where, fmt.Sprintf("m.stock_qty >= $%d", argIdx))
		args = append(args, inventory.MinStock)
		argIdx++
	}
	if inventory.HideOutOfStock {
		where = append(where, "m.stock_qty > 0")
	}
	if inventory.ShowExpiryAlert {
		// We'll add expiry info to the select
	}

	whereClause := strings.Join(where, " AND ")

	// Build the query with grouping
	query := fmt.Sprintf(`
		SELECT `+groupedOfferColumns+`, %s as group_key
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		 WHERE %s
		 ORDER BY %s, %s
		 LIMIT $%d
	`, groupCol, whereClause, groupCol, sortClause, argIdx)

	args = append(args, limit)

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return GroupedOffersResult{}, err
	}
	defer rows.Close()

	type rawOffer struct {
		Offer
		Category     string
		Manufacturer string
		DosageForm   string
		RxRequired   bool
		StockQty     int
		ExpiryDate   *time.Time
		GroupKey     string
	}

	groupMap := make(map[string]*OfferGroup)
	total := 0

	for rows.Next() {
		var ro rawOffer
		var expiryDate *time.Time
		if err := rows.Scan(&ro.MedicineID, &ro.Name, &ro.CompanyName, &ro.CompanyID, &ro.ProductType,
			&ro.Brand, &ro.GenericName, &ro.Strength,
			&ro.Price, &ro.BulkPrice, &ro.UnitsPerBox, &ro.BoxesPerCarton,
			&ro.Category, &ro.Manufacturer, &ro.DosageForm, &ro.RxRequired,
			&ro.StockQty, &expiryDate, &ro.GroupKey, &ro.UpdatedAt); err != nil {
			return GroupedOffersResult{}, err
		}
		ro.ExpiryDate = expiryDate

		// Apply inventory filters post-query for expiry
		if inventory.ShowExpiryAlert && ro.ExpiryDate != nil {
			daysUntil := int(time.Until(*ro.ExpiryDate).Hours() / 24)
			if daysUntil <= 0 {
				continue // Skip expired products
			}
		}

		gk := strings.TrimSpace(ro.GroupKey)
		if gk == "" {
			gk = "Uncategorized"
		}

		grp, ok := groupMap[gk]
		if !ok {
			grp = &OfferGroup{GroupKey: gk}
			groupMap[gk] = grp
		}

		// Check max per group
		if grouping.MaxPerGroup > 0 && len(grp.Offers) >= grouping.MaxPerGroup {
			continue
		}

		grp.Offers = append(grp.Offers, ro.Offer)
		total++
	}

	// Convert map to sorted slice
	groups := make([]OfferGroup, 0, len(groupMap))
	for _, grp := range groupMap {
		// Sort offers within group
		sort.Slice(grp.Offers, func(i, j int) bool {
			switch grouping.SortBy {
			case "price_asc":
				return grp.Offers[i].Price < grp.Offers[j].Price
			case "price_desc":
				return grp.Offers[i].Price > grp.Offers[j].Price
			case "updated_at":
				return grp.Offers[i].UpdatedAt.After(grp.Offers[j].UpdatedAt)
			default:
				return grp.Offers[i].Name < grp.Offers[j].Name
			}
		})
		groups = append(groups, *grp)
	}

	// Sort groups by label
	sort.Slice(groups, func(i, j int) bool {
		return groups[i].GroupLabel < groups[j].GroupLabel
	})

	// Set group labels
	for i := range groups {
		if grouping.HeaderFmt != "" {
			// Simple template replacement
			groups[i].GroupLabel = strings.ReplaceAll(grouping.HeaderFmt, "{{"+grouping.ByField+"}}", groups[i].GroupKey)
		} else {
			groups[i].GroupLabel = groups[i].GroupKey
		}
	}

	return GroupedOffersResult{Groups: groups, Total: total}, rows.Err()
}

// ListApprovedOffersFiltered returns approved products with inventory filtering (no grouping).
func (c *SupabaseClient) ListApprovedOffersFiltered(ctx context.Context, workspaceID, companyID string, limit int, inventory ChannelInventoryFilter) ([]Offer, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrWorkspaceRequired
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}

	where := []string{
		"co.workspace_id = $1",
		"co.org_type = 'import'",
		"co.promotions_paused = false",
		"m.promotion_status = $2",
	}
	args := []any{workspaceID, PromotionApproved}
	argIdx := 3

	if companyID != "" {
		where = append(where, fmt.Sprintf("co.id = $%d", argIdx))
		args = append(args, companyID)
		argIdx++
	}

	if inventory.MinStock > 0 {
		where = append(where, fmt.Sprintf("m.stock_qty >= $%d", argIdx))
		args = append(args, inventory.MinStock)
		argIdx++
	}
	if inventory.HideOutOfStock {
		where = append(where, "m.stock_qty > 0")
	}

	whereClause := strings.Join(where, " AND ")

	projection := `
		SELECT m.id::text, m.name, co.name, co.id::text, m.product_type,
		       COALESCE(m.brand,''), COALESCE(m.generic_name,''), COALESCE(m.strength,''),
		       COALESCE(m.price, 0)::float8, COALESCE(m.bulk_price, 0)::float8,
		       m.units_per_box, m.boxes_per_carton, m.updated_at
		  FROM medicines m
		  JOIN companies co ON co.id = m.company_id AND co.deleted_at IS NULL
		 WHERE ` + whereClause + `
		 ORDER BY m.updated_at DESC
		 LIMIT $` + fmt.Sprint(argIdx)

	args = append(args, limit)

	rows, err := c.pool.Query(ctx, projection, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var offers []Offer
	for rows.Next() {
		var o Offer
		if err := rows.Scan(&o.MedicineID, &o.Name, &o.CompanyName, &o.CompanyID, &o.ProductType,
			&o.Brand, &o.GenericName, &o.Strength,
			&o.Price, &o.BulkPrice, &o.UnitsPerBox, &o.BoxesPerCarton, &o.UpdatedAt); err != nil {
			return nil, err
		}
		offers = append(offers, o)
	}
	return offers, rows.Err()
}
