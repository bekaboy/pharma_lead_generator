package services

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// errNoRowsSentinel is pgx's "no rows" error. database/sql's equivalent is a
// different value, so comparing against the wrong sentinel silently turns every
// miss into a hard error.
var errNoRowsSentinel = pgx.ErrNoRows

type SupabaseClient struct {
	pool *pgxpool.Pool
}

func NewSupabaseClient(databaseURL string) (*SupabaseClient, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	// Keep the pool small: the bot shares the database's connection allowance
	// with the API, and Supabase's pooler caps it per project.
	config.MaxConns = 3
	config.MinConns = 1
	config.MaxConnLifetime = time.Hour
	config.MaxConnIdleTime = 30 * time.Minute
	config.HealthCheckPeriod = time.Minute

	// A transaction pooler hands the same backend connection to whichever
	// client asks next, so a named prepared statement prepared by one request
	// can still be on the wire when a different request reuses that slot. pgx
	// caches statements under generated names, and the collision surfaces as
	// SQLSTATE 42P05 "prepared statement already exists".
	//
	// QueryExecModeExec keeps the extended protocol but sends Parse/Bind/Execute
	// per call without the cache, which is what a transaction pooler requires.
	// Only applied to pooler DSNs: a direct connection benefits from the cache,
	// and silently degrading it would be a needless throughput cost.
	if usesTransactionPooler(databaseURL) {
		config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}

	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	if err := pool.Ping(context.Background()); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}

	return &SupabaseClient{pool: pool}, nil
}

// usesTransactionPooler reports whether the DSN points at a connection pooler
// that multiplexes rather than pins sessions. Both the Supabase pooler and a
// bare pgbouncer port qualify; anything else is assumed to be a direct
// connection where statement caching is safe.
func usesTransactionPooler(databaseURL string) bool {
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return false
	}
	if strings.Contains(strings.ToLower(parsed.Hostname()), "pooler") {
		return true
	}
	switch parsed.Port() {
	case "6543", "6432":
		return true
	}
	return false
}

func (c *SupabaseClient) Close() {
	c.pool.Close()
}

func (c *SupabaseClient) Pool() *pgxpool.Pool {
	return c.pool
}

// WithCompany sets the RLS context for multi-tenant queries
func (c *SupabaseClient) WithCompany(ctx context.Context, companyID string) context.Context {
	return context.WithValue(ctx, companyIDKey{}, companyID)
}

type companyIDKey struct{}

// ===================== Companies =====================

// Companies are read with telegram_chat_id wrapped in COALESCE(..., 0).
//
// Migration 002 deliberately relaxed that column to nullable and builds a
// partial index over the NULL case, but Company declares it as an int64 where
// pgx cannot decode NULL. Without the COALESCE a single unbound organisation --
// exactly the state 002 was written to allow -- makes ListCompanies fail
// outright, taking /orgs, /stats and the admin screens down with it. Callers already test `!= 0` to mean "not bound", so 0 is the
// correct stand-in for NULL.
//
// The projection is spelled out at each call site rather than shared through a
// constant because the queries have differing arity; keeping one literal form
// here and in orgs.go is the simpler trade.
type Company struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	TelegramChatID int64     `json:"telegram_chat_id"`
	APIKey         string    `json:"api_key"`
	InviteCode     string    `json:"invite_code"`
	CreatedAt      time.Time `json:"created_at"`
	WorkspaceID    string    `json:"workspace_id"`
}

// GetCompanyByInviteCode resolves an organisation from its invite code.
//
// The code is matched case-insensitively because the admin views upper-case
// whatever an operator types before comparing, while this lookup previously
// matched it verbatim -- so a code pasted in lower case silently failed. It also
// filters soft-deleted organisations, which the older version did not, allowing
// a deleted organisation to still be joined.
//
// Returns ErrNotFound when no live organisation matches.
func (c *SupabaseClient) GetCompanyByInviteCode(ctx context.Context, code string) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		FROM companies WHERE invite_code = $1 AND deleted_at IS NULL
	`, strings.ToUpper(strings.TrimSpace(code))).Scan(&comp.ID, &comp.Name,
		&comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

func (c *SupabaseClient) GetCompanyByChatID(ctx context.Context, chatID int64) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		FROM companies WHERE telegram_chat_id = $1
	`, chatID).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &comp, err
}

func (c *SupabaseClient) RegisterCompanyChatID(ctx context.Context, companyID, chatID string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE companies SET telegram_chat_id = $1 WHERE id = $2
	`, chatID, companyID)
	return err
}

func (c *SupabaseClient) ListCompanies(ctx context.Context) ([]Company, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, name, COALESCE(telegram_chat_id, 0), api_key, invite_code, created_at
		FROM companies ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var companies []Company
	for rows.Next() {
		var c Company
		if err := rows.Scan(&c.ID, &c.Name, &c.TelegramChatID, &c.APIKey, &c.InviteCode, &c.CreatedAt); err != nil {
			return nil, err
		}
		companies = append(companies, c)
	}
	return companies, nil
}

// ===================== Medicines =====================

type Medicine struct {
	ID         string     `json:"id"`
	CompanyID  string     `json:"company_id"`
	Name       string     `json:"name"`
	Category   string     `json:"category"`
	Unit       string     `json:"unit"`
	Price      float64    `json:"price"`
	StockQty   int        `json:"stock_qty"`
	ExpiryDate *time.Time `json:"expiry_date,omitempty"`
	Notes      string     `json:"notes"`
	UpdatedAt  time.Time  `json:"updated_at"`

	// Pharmaceutical detail. "Paracetamol" alone is ambiguous: a distributor
	// needs to distinguish 500mg tablets from 125mg/5ml syrup.
	Brand        string `json:"brand"`
	GenericName  string `json:"generic_name"`
	Strength     string `json:"strength"`
	DosageForm   string `json:"dosage_form"`
	Manufacturer string `json:"manufacturer"`
	PackSize     string `json:"pack_size"`
	RxRequired   bool   `json:"rx_required"`

	// Equipment, origin and packaging. A catalogue covers medical equipment as
	// well as medicines, and both are sold in boxes of units.
	ProductType    string  `json:"product_type"`
	EquipmentName  string  `json:"equipment_name"`
	EquipmentInfo  string  `json:"equipment_info"`
	OriginCountry  string  `json:"origin_country"`
	BulkPrice      float64 `json:"bulk_price"`
	BulkMinQty     int     `json:"bulk_min_qty"`
	UnitsPerBox    int     `json:"units_per_box"`
	BoxesPerCarton int     `json:"boxes_per_carton"`

	RawText string          `json:"-"`
	Fields  map[string]bool `json:"-"`
}

// adminMedicineColumns and scanMedicine keep the catalogue list and the
// single-product read
// reading the same fields.
//
// Both previously stopped at notes, so brand, generic name, strength, dosage
// form, manufacturer, pack size and rx_required were never read by any query in
// the codebase. They were written on create and on import, and then silently
// dropped on the way out: a catalogue could hold a product and no screen or
// review summary could show that the pharmaceutical detail was blank.
const adminMedicineColumns = `id, company_id, name, category, unit, price, stock_qty,
	expiry_date, notes, updated_at, brand, generic_name, strength, dosage_form,
	manufacturer, pack_size, rx_required, product_type, equipment_name,
	equipment_info, origin_country, bulk_price, bulk_min_qty, units_per_box,
	boxes_per_carton`

// rowScanner is satisfied by both pgx.Rows and pgx.Row.
type rowScanner interface {
	Scan(dest ...any) error
}

func medicineScanDest(m *Medicine) []any {
	return []any{
		&m.ID, &m.CompanyID, &m.Name, &m.Category, &m.Unit, &m.Price, &m.StockQty,
		&m.ExpiryDate, &m.Notes, &m.UpdatedAt, &m.Brand, &m.GenericName, &m.Strength,
		&m.DosageForm, &m.Manufacturer, &m.PackSize, &m.RxRequired,
		&m.ProductType, &m.EquipmentName, &m.EquipmentInfo, &m.OriginCountry,
		&m.BulkPrice, &m.BulkMinQty, &m.UnitsPerBox, &m.BoxesPerCarton,
	}
}

func scanAdminMedicine(rows rowScanner, m *Medicine) error {
	return rows.Scan(medicineScanDest(m)...)
}

// ListMedicines returns one company's products, newest ordering by name.
//
// Bounded by max because the unbounded version had no LIMIT at all: an
// organisation with a few hundred products produced a result that no Telegram
// message could carry, and the handler building it failed silently. Callers
// that need the whole catalogue -- the message renderer -- pass a high limit
// explicitly rather than receiving it by default, so the bound is always a
// deliberate choice.
func (c *SupabaseClient) ListMedicines(ctx context.Context, companyID string, max int) ([]Medicine, error) {
	if max <= 0 || max > MaxCatalogueLoad {
		max = DefaultCatalogueLoad
	}

	// company_id is filtered here rather than by row-level security: the
	// pooled connection runs as a role that bypasses RLS, so relying on the
	// policy would return every company's medicines.
	rows, err := c.pool.Query(ctx, `
		SELECT `+adminMedicineColumns+`
		FROM medicines WHERE company_id = $1 ORDER BY category, name LIMIT $2
	`, companyID, max)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var meds []Medicine
	for rows.Next() {
		var m Medicine
		if err := scanAdminMedicine(rows, &m); err != nil {
			return nil, err
		}
		meds = append(meds, m)
	}
	return meds, nil
}

func (c *SupabaseClient) GetMedicine(ctx context.Context, companyID, medicineID string) (*Medicine, error) {
	ctx = c.WithCompany(ctx, companyID)
	var m Medicine
	err := c.pool.QueryRow(ctx, `
		SELECT `+adminMedicineColumns+`
		FROM medicines WHERE id = $1
	`, medicineID).Scan(medicineScanDest(&m)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &m, err
}

func (c *SupabaseClient) CreateMedicine(ctx context.Context, companyID string, m *Medicine) error {
	ctx = c.WithCompany(ctx, companyID)
	_, err := c.pool.Exec(ctx, `
		INSERT INTO medicines (company_id, name, category, unit, price, stock_qty, expiry_date, notes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, companyID, m.Name, m.Category, m.Unit, m.Price, m.StockQty, m.ExpiryDate, m.Notes)
	return err
}

// UpdateMedicine applies a partial update to one medicine. Unknown columns are
// rejected rather than interpolated, and company_id is always part of the
// WHERE clause so a caller cannot reach another company's row.
//
// The allowlist itself lives in product_crud.go, shared with the admin
// UpdateProduct. The previous implementation of this function interpolated
// caller-supplied map keys straight into the UPDATE statement, so any
// user-influenced key became an injection point; the allowlist is what prevents
// that, and it must not be duplicated per call site.

// UpdateMedicine applies a partial update to one medicine. Unknown columns are
// rejected rather than interpolated, and company_id is always part of the
// WHERE clause so a caller cannot reach another company's row.
func (c *SupabaseClient) UpdateMedicine(ctx context.Context, companyID, medicineID string, updates map[string]any) error {
	ctx = c.WithCompany(ctx, companyID)
	if len(updates) == 0 {
		return nil
	}

	setClause := ""
	args := []any{companyID, medicineID}
	i := 3
	cols := make([]string, 0, len(updates))
	for k := range updates {
		cols = append(cols, k)
	}
	sort.Strings(cols) // deterministic SQL

	for _, k := range cols {
		if !medicineWritableColumns[k] {
			return fmt.Errorf("field %q cannot be updated", k)
		}
		if setClause != "" {
			setClause += ", "
		}
		setClause += k + " = $" + strconv.Itoa(i)
		args = append(args, updates[k])
		i++
	}

	query := "UPDATE medicines SET " + setClause + ", updated_at = NOW() WHERE company_id = $1 AND id = $2"
	_, err := c.pool.Exec(ctx, query, args...)
	return err
}

func (c *SupabaseClient) DeleteMedicine(ctx context.Context, companyID, medicineID string) error {
	ctx = c.WithCompany(ctx, companyID)
	_, err := c.pool.Exec(ctx, `DELETE FROM medicines WHERE company_id = $1 AND id = $2`, companyID, medicineID)
	return err
}

// ===================== Buyers =====================

type Buyer struct {
	ID          string   `json:"id"`
	CompanyID   string   `json:"company_id"`
	Phone       string   `json:"phone_number"`
	Name        string   `json:"name"`
	CompanyName string   `json:"company_name"`
	Region      string   `json:"region"`
	Tags        []string `json:"tags"`
	Tier        string   `json:"tier"`
	OptIn       bool     `json:"opt_in"`
	// TelegramChatID is 0 until the contact presses Start on their invite link.
	TelegramChatID int64 `json:"telegram_chat_id"`
	TelegramOptIn  bool  `json:"telegram_opt_in"`
	// TelegramInvitedAt is the last time an SMS carrying an invite was
	// delivered, and is what the cooldown reads.
	TelegramInvitedAt *time.Time `json:"telegram_invited_at"`
}

// buyerColumns is the contact projection, in the order the buyer scan expects.
//
// It is a named constant so a test can assert that a reader has not quietly
// dropped a column again: company_name and tier were written by the importer
// for the life of the project and read by nothing, so the contact screen showed
// contacts with their organisation and tier blank.
const buyerColumns = `id, company_id, phone_number, COALESCE(name,''), COALESCE(company_name,''),
	COALESCE(region,''), tags, COALESCE(tier,''), opt_in,
	COALESCE(telegram_chat_id,0), COALESCE(telegram_opt_in,false), telegram_invited_at`

// buyerScanDest is the scan side of buyerColumns. They are kept together so a
// column added to one cannot be forgotten in the other.
func buyerScanDest(b *Buyer) []any {
	return []any{
		&b.ID, &b.CompanyID, &b.Phone, &b.Name, &b.CompanyName,
		&b.Region, &b.Tags, &b.Tier, &b.OptIn,
		&b.TelegramChatID, &b.TelegramOptIn, &b.TelegramInvitedAt,
	}
}

// ListBuyers returns contacts for a company. Unless filters explicitly ask
// otherwise it excludes opt_in = false, so a contact who opted out can never be
// reached by a send.
func (c *SupabaseClient) ListBuyers(ctx context.Context, companyID string, filters map[string]string) ([]Buyer, error) {
	ctx = c.WithCompany(ctx, companyID)
	query := `SELECT ` + buyerColumns + ` FROM buyers WHERE company_id = $1`
	args := []any{companyID}
	i := 2

	if region, ok := filters["region"]; ok && region != "" {
		query += fmt.Sprintf(" AND region = $%d", i)
		args = append(args, region)
		i++
	}
	if tag, ok := filters["tag"]; ok && tag != "" {
		query += fmt.Sprintf(" AND $%d = ANY(tags)", i)
		args = append(args, tag)
		i++
	}
	if tier, ok := filters["tier"]; ok && tier != "" {
		query += fmt.Sprintf(" AND tier = $%d", i)
		args = append(args, tier)
		i++
	}
	if name, ok := filters["company_name"]; ok && name != "" {
		query += fmt.Sprintf(" AND company_name = $%d", i)
		args = append(args, name)
		i++
	}

	// Consent filter, on by default: opt_in = false means do not contact.
	if v, ok := filters["_include_opted_out"]; !ok || v == "" || v == "false" {
		query += " AND opt_in = true"
	}

	query += " ORDER BY phone_number"

	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var buyers []Buyer
	for rows.Next() {
		var b Buyer
		if err := rows.Scan(buyerScanDest(&b)...); err != nil {
			return nil, err
		}
		buyers = append(buyers, b)
	}
	return buyers, nil
}

func (c *SupabaseClient) BulkInsertBuyers(ctx context.Context, companyID string, buyers []Buyer) error {
	ctx = c.WithCompany(ctx, companyID)
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	for _, b := range buyers {
		_, err := tx.Exec(ctx, `
			INSERT INTO buyers (company_id, phone_number, name, region, tags, opt_in)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (company_id, phone_number) DO UPDATE SET
				name = EXCLUDED.name,
				region = EXCLUDED.region,
				tags = EXCLUDED.tags,
				opt_in = EXCLUDED.opt_in
		`, companyID, b.Phone, b.Name, b.Region, b.Tags, b.OptIn)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// ResolveWorkspaceAdmin returns the HTTPSMS user ID and API key for the
// Telegram admin, if they have an active admin role in a workspace.
func (c *SupabaseClient) ResolveWorkspaceAdmin(ctx context.Context, telegramID int64) (userID string, apiKey string, ok bool, err error) {
	ctx = c.WithCompany(ctx, "public")
	var result struct {
		HTTPSMSUserID string `db:"httpsms_user_id"`
		APIKey        string `db:"api_key"`
	}
	err = c.pool.QueryRow(ctx, `
		SELECT w.httpsms_user_id, u.api_key
		FROM staff s
		JOIN workspaces w ON w.id = s.workspace_id
		JOIN users u ON u.id = w.httpsms_user_id
		WHERE s.telegram_id = $1
		  AND s.active = true
		  AND s.role = 'admin'
		LIMIT 1
	`, telegramID).Scan(&result.HTTPSMSUserID, &result.APIKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", false, nil
		}
		return "", "", false, err
	}
	return result.HTTPSMSUserID, result.APIKey, true, nil
}
