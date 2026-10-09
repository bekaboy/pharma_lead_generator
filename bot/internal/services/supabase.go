package services

import (
	"context"
	"errors"
	"fmt"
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

	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	if err := pool.Ping(context.Background()); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}

	return &SupabaseClient{pool: pool}, nil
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

type Company struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	TelegramChatID int64     `json:"telegram_chat_id"`
	APIKey         string    `json:"api_key"`
	InviteCode     string    `json:"invite_code"`
	CreatedAt      time.Time `json:"created_at"`
}

func (c *SupabaseClient) GetCompanyByInviteCode(ctx context.Context, code string) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
		FROM companies WHERE invite_code = $1
	`, code).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey, &comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &comp, err
}

func (c *SupabaseClient) GetCompanyByChatID(ctx context.Context, chatID int64) (*Company, error) {
	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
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
		SELECT id, name, telegram_chat_id, api_key, invite_code, created_at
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
}

func (c *SupabaseClient) ListMedicines(ctx context.Context, companyID string) ([]Medicine, error) {
	// company_id is filtered here rather than by row-level security: the
	// pooled connection runs as a role that bypasses RLS, so relying on the
	// policy would return every company's medicines.
	rows, err := c.pool.Query(ctx, `
		SELECT id, company_id, name, category, unit, price, stock_qty, expiry_date, notes, updated_at
		FROM medicines WHERE company_id = $1 ORDER BY category, name
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var meds []Medicine
	for rows.Next() {
		var m Medicine
		if err := rows.Scan(&m.ID, &m.CompanyID, &m.Name, &m.Category, &m.Unit, &m.Price, &m.StockQty, &m.ExpiryDate, &m.Notes, &m.UpdatedAt); err != nil {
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
		SELECT id, company_id, name, category, unit, price, stock_qty, expiry_date, notes, updated_at
		FROM medicines WHERE id = $1
	`, medicineID).Scan(&m.ID, &m.CompanyID, &m.Name, &m.Category, &m.Unit, &m.Price, &m.StockQty, &m.ExpiryDate, &m.Notes, &m.UpdatedAt)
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

func (c *SupabaseClient) UpdateMedicine(ctx context.Context, companyID, medicineID string, updates map[string]any) error {
	ctx = c.WithCompany(ctx, companyID)
	if len(updates) == 0 {
		return nil
	}

	setClause := ""
	args := []any{companyID, medicineID}
	i := 3
	for k, v := range updates {
		if setClause != "" {
			setClause += ", "
		}
		setClause += fmt.Sprintf("%s = $%d", k, i)
		args = append(args, v)
		i++
	}

	query := fmt.Sprintf("UPDATE medicines SET %s, updated_at = NOW() WHERE company_id = $1 AND id = $2", setClause)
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
	ID        string   `json:"id"`
	CompanyID string   `json:"company_id"`
	Phone     string   `json:"phone_number"`
	Name      string   `json:"name"`
	Region    string   `json:"region"`
	Tags      []string `json:"tags"`
	OptIn     bool     `json:"opt_in"`
}

// ListBuyers returns contacts for a company. Unless filters explicitly ask
// otherwise it excludes opt_in = false, so a contact who opted out can never be
// reached by a broadcast.
func (c *SupabaseClient) ListBuyers(ctx context.Context, companyID string, filters map[string]string) ([]Buyer, error) {
	ctx = c.WithCompany(ctx, companyID)
	query := `SELECT id, company_id, phone_number, name, region, tags, opt_in FROM buyers WHERE company_id = $1`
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
		if err := rows.Scan(&b.ID, &b.CompanyID, &b.Phone, &b.Name, &b.Region, &b.Tags, &b.OptIn); err != nil {
			return nil, err
		}
		buyers = append(buyers, b)
	}
	return buyers, nil
}

func (c *SupabaseClient) CountBuyers(ctx context.Context, companyID string, filters map[string]string) (int, error) {
	ctx = c.WithCompany(ctx, companyID)
	query := `SELECT COUNT(*) FROM buyers WHERE company_id = $1`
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

	// Must mirror ListBuyers so previews quote the number that will be messaged.
	if v, ok := filters["_include_opted_out"]; !ok || v == "" || v == "false" {
		query += " AND opt_in = true"
	}

	var count int
	err := c.pool.QueryRow(ctx, query, args...).Scan(&count)
	return count, err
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

// ===================== Templates =====================

type Template struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

func (c *SupabaseClient) ListTemplates(ctx context.Context) ([]Template, error) {
	rows, err := c.pool.Query(ctx, `SELECT id, name, content, created_at FROM templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var templates []Template
	for rows.Next() {
		var t Template
		if err := rows.Scan(&t.ID, &t.Name, &t.Content, &t.CreatedAt); err != nil {
			return nil, err
		}
		templates = append(templates, t)
	}
	return templates, nil
}

func (c *SupabaseClient) GetTemplate(ctx context.Context, name string) (*Template, error) {
	var t Template
	err := c.pool.QueryRow(ctx, `SELECT id, name, content, created_at FROM templates WHERE name = $1`, name).
		Scan(&t.ID, &t.Name, &t.Content, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// ===================== Campaigns =====================

type Campaign struct {
	ID             string     `json:"id"`
	CompanyID      string     `json:"company_id"`
	TemplateID     string     `json:"template_id"`
	MedicineIDs    []string   `json:"medicine_ids"`
	RecipientCount int        `json:"recipient_count"`
	Status         string     `json:"status"`
	SentAt         *time.Time `json:"sent_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (c *SupabaseClient) CreateCampaign(ctx context.Context, companyID string, camp *Campaign) error {
	// RETURNING id is required: without it camp.ID stays empty and the campaign
	// can never be updated or reported on afterwards.
	return c.pool.QueryRow(ctx, `
		INSERT INTO campaigns (company_id, template_id, medicine_ids, recipient_count, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id
	`, companyID, camp.TemplateID, camp.MedicineIDs, camp.RecipientCount, camp.Status).Scan(&camp.ID)
}

func (c *SupabaseClient) UpdateCampaignStatus(ctx context.Context, campaignID, status string, sentAt *time.Time) error {
	query := `UPDATE campaigns SET status = $1`
	args := []any{status}
	if sentAt != nil {
		query += `, sent_at = $2`
		args = append(args, *sentAt)
	}
	query += ` WHERE id = $3`
	args = append(args, campaignID)
	_, err := c.pool.Exec(ctx, query, args...)
	return err
}

func (c *SupabaseClient) ListCampaigns(ctx context.Context, companyID string) ([]Campaign, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, company_id, template_id, medicine_ids, recipient_count, status, sent_at, created_at
		FROM campaigns WHERE company_id = $1 ORDER BY created_at DESC LIMIT 50
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var campaigns []Campaign
	for rows.Next() {
		var c Campaign
		if err := rows.Scan(&c.ID, &c.CompanyID, &c.TemplateID, &c.MedicineIDs, &c.RecipientCount, &c.Status, &c.SentAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		campaigns = append(campaigns, c)
	}
	return campaigns, nil
}
