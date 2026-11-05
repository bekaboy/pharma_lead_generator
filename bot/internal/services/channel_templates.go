package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ChannelTemplateConfig defines the structure of a channel post template.
type ChannelTemplateConfig struct {
	Layout        string                    `json:"layout"` // "card" | "list"
	Header        string                    `json:"header"` // Template with {{CompanyName}}, {{Category}}
	Item          string                    `json:"item"`   // Template with {{Name}}, {{Strength}}, {{Price}}, {{BulkPrice}}, {{UnitsPerBox}}, {{BoxesPerCarton}}, {{RxBadge}}
	Footer        string                    `json:"footer"` // Template with {{UnitsPerBox}}, {{BoxesPerCarton}}
	ShowImage     bool                      `json:"show_image"`
	ShowBulkPrice bool                      `json:"show_bulk_price"`
	ShowRxBadge   bool                      `json:"show_rx_badge"`
	CTAButton     *ChannelTemplateCTA       `json:"cta_button,omitempty"`
	Disclaimer    string                    `json:"disclaimer"`
	Grouping      *ChannelTemplateGrouping  `json:"grouping,omitempty"`
	Inventory     *ChannelTemplateInventory `json:"inventory,omitempty"`
}

// ChannelTemplateCTA defines a call-to-action button.
type ChannelTemplateCTA struct {
	Text string `json:"text"`
	Type string `json:"type"` // "website" | "web_app" | "copy"
	URL  string `json:"url,omitempty"`
}

// ChannelTemplateGrouping defines how products are grouped in the post.
type ChannelTemplateGrouping struct {
	ByField     string `json:"by_field"` // "category", "manufacturer", "dosage_form", "rx_required", "product_type"
	SortBy      string `json:"sort_by"`  // "price_asc", "price_desc", "name", "updated_at"
	MaxPerGroup int    `json:"max_per_group"`
	ShowHeaders bool   `json:"show_headers"`
	HeaderFmt   string `json:"header_format"` // "{{Category}}"
}

// ChannelTemplateInventory defines inventory-aware filtering.
type ChannelTemplateInventory struct {
	MinStock          int  `json:"min_stock"`
	ShowStockLevel    bool `json:"show_stock_level"`
	HideOutOfStock    bool `json:"hide_out_of_stock"`
	ShowExpiryAlert   bool `json:"show_expiry_alert"`
	ExpiryWarningDays int  `json:"expiry_warning_days"`
}

// ChannelTemplate is a stored template for channel posts.
type ChannelTemplate struct {
	ID          string
	WorkspaceID string
	Name        string
	Description sql.NullString
	Config      ChannelTemplateConfig
	IsDefault   bool
	CreatedBy   int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// EnsureDefaultTemplates creates built-in templates for a workspace if they don't exist.
func (c *SupabaseClient) EnsureDefaultTemplates(ctx context.Context, workspaceID string, createdBy int64) error {
	defaults := []struct {
		Name        string
		Description string
		Config      ChannelTemplateConfig
		IsDefault   bool
	}{
		{
			Name:        "Minimal",
			Description: "Name + price only, fast scanning",
			IsDefault:   true,
			Config: ChannelTemplateConfig{
				Layout:        "list",
				Header:        "🏷 {{CompanyName}}",
				Item:          "• {{Name}} — {{Price}} ETB",
				Footer:        "",
				ShowImage:     false,
				ShowBulkPrice: false,
				ShowRxBadge:   false,
			},
		},
		{
			Name:        "Clinical",
			Description: "Generic + Strength + DosageForm + Rx badge",
			Config: ChannelTemplateConfig{
				Layout:        "card",
				Header:        "💊 {{CompanyName}} — {{Category}}",
				Item:          "• *{{Name}}* ({{GenericName}} {{Strength}}, {{DosageForm}}){{#if RxBadge}} 🔴 Rx{{/if}} — {{Price}} ETB",
				Footer:        "📦 {{UnitsPerBox}}/box · {{BoxesPerCarton}}/carton",
				ShowImage:     true,
				ShowBulkPrice: true,
				ShowRxBadge:   true,
				Disclaimer:    "Rx items require valid prescription. Consult your healthcare provider.",
			},
		},
		{
			Name:        "Promotional",
			Description: "Image + BulkPrice + Limited stock badge",
			Config: ChannelTemplateConfig{
				Layout:        "card",
				Header:        "🔥 Special Offers — {{CompanyName}}",
				Item:          "• *{{Name}}* — {{Price}} ETB{{#if BulkPrice}} (Bulk {{BulkPrice}} ETB){{/if}}{{#if LowStock}} ⚠️ Low Stock{{/if}}",
				Footer:        "📦 {{UnitsPerBox}}/box · Order: {{CompanyPhone}}",
				ShowImage:     true,
				ShowBulkPrice: true,
				ShowRxBadge:   false,
				CTAButton: &ChannelTemplateCTA{
					Text: "🛒 Order Now",
					Type: "website",
				},
			},
		},
		{
			Name:        "Clearance",
			Description: "Expiry date + discount + Clearance tag",
			Config: ChannelTemplateConfig{
				Layout:        "list",
				Header:        "🏷 Clearance Sale — {{CompanyName}}",
				Item:          "• {{Name}} ({{Strength}}) — {{Price}} ETB ⚠️ Expires {{ExpiryDate}}",
				Footer:        "Limited quantities. {{CompanyPhone}}",
				ShowImage:     false,
				ShowBulkPrice: true,
				ShowRxBadge:   false,
				Inventory: &ChannelTemplateInventory{
					ShowExpiryAlert:   true,
					ExpiryWarningDays: 90,
				},
			},
		},
	}

	for _, d := range defaults {
		configJSON, _ := json.Marshal(d.Config)
		_, err := c.pool.Exec(ctx, `
			INSERT INTO channel_templates (workspace_id, name, description, config, is_default, created_by)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (workspace_id, name) DO NOTHING
		`, workspaceID, d.Name, d.Description, configJSON, d.IsDefault, createdBy)
		if err != nil {
			return fmt.Errorf("seed template %s: %w", d.Name, err)
		}
	}
	return nil
}

// ListChannelTemplates returns all templates for a workspace.
func (c *SupabaseClient) ListChannelTemplates(ctx context.Context, workspaceID string) ([]ChannelTemplate, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return nil, ErrWorkspaceRequired
	}
	rows, err := c.pool.Query(ctx, `
		SELECT id::text, workspace_id::text, name, description, config, is_default, created_by, created_at, updated_at
		  FROM channel_templates
		 WHERE workspace_id = $1
		 ORDER BY is_default DESC, name
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ChannelTemplate
	for rows.Next() {
		var t ChannelTemplate
		var configJSON []byte
		if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.Description, &configJSON, &t.IsDefault, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(configJSON, &t.Config); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetChannelTemplate returns one template by ID.
func (c *SupabaseClient) GetChannelTemplate(ctx context.Context, workspaceID, templateID string) (*ChannelTemplate, error) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(templateID) == "" {
		return nil, ErrNotFound
	}
	var t ChannelTemplate
	var configJSON []byte
	err := c.pool.QueryRow(ctx, `
		SELECT id::text, workspace_id::text, name, description, config, is_default, created_by, created_at, updated_at
		  FROM channel_templates
		 WHERE workspace_id = $1 AND id = $2
	`, workspaceID, templateID).Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.Description, &configJSON, &t.IsDefault, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(configJSON, &t.Config); err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateChannelTemplate creates a new template.
func (c *SupabaseClient) CreateChannelTemplate(ctx context.Context, workspaceID, name, description string, config ChannelTemplateConfig, createdBy int64) (*ChannelTemplate, error) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(name) == "" {
		return nil, ErrWorkspaceRequired
	}
	configJSON, _ := json.Marshal(config)
	var t ChannelTemplate
	err := c.pool.QueryRow(ctx, `
		INSERT INTO channel_templates (workspace_id, name, description, config, created_by)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text, workspace_id::text, name, description, config, is_default, created_by, created_at, updated_at
	`, workspaceID, name, description, configJSON, createdBy).Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.Description, &configJSON, &t.IsDefault, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			return nil, fmt.Errorf("template %q already exists", name)
		}
		return nil, err
	}
	if err := json.Unmarshal(configJSON, &t.Config); err != nil {
		return nil, err
	}
	return &t, nil
}

// UpdateChannelTemplate updates an existing template.
func (c *SupabaseClient) UpdateChannelTemplate(ctx context.Context, workspaceID, templateID string, name, description *string, config *ChannelTemplateConfig, isDefault *bool) (*ChannelTemplate, error) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(templateID) == "" {
		return nil, ErrNotFound
	}

	// Build dynamic update
	sets := []string{}
	args := []any{workspaceID, templateID}
	argNum := 3

	if name != nil {
		sets = append(sets, fmt.Sprintf("name = $%d", argNum))
		args = append(args, *name)
		argNum++
	}
	if description != nil {
		sets = append(sets, fmt.Sprintf("description = $%d", argNum))
		args = append(args, *description)
		argNum++
	}
	if config != nil {
		configJSON, _ := json.Marshal(config)
		sets = append(sets, fmt.Sprintf("config = $%d", argNum))
		args = append(args, configJSON)
		argNum++
	}
	if isDefault != nil {
		// If setting as default, unset other defaults first
		if *isDefault {
			_, _ = c.pool.Exec(ctx, `UPDATE channel_templates SET is_default = false WHERE workspace_id = $1 AND id != $2`, workspaceID, templateID)
		}
		sets = append(sets, fmt.Sprintf("is_default = $%d", argNum))
		args = append(args, *isDefault)
		argNum++
	}

	if len(sets) == 0 {
		return c.GetChannelTemplate(ctx, workspaceID, templateID)
	}

	sets = append(sets, "updated_at = now()")
	query := fmt.Sprintf(`
		UPDATE channel_templates
		   SET %s
		 WHERE workspace_id = $1 AND id = $2
		RETURNING id::text, workspace_id::text, name, description, config, is_default, created_by, created_at, updated_at
	`, strings.Join(sets, ", "))

	var t ChannelTemplate
	var configJSON []byte
	err := c.pool.QueryRow(ctx, query, args...).Scan(&t.ID, &t.WorkspaceID, &t.Name, &t.Description, &configJSON, &t.IsDefault, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(configJSON, &t.Config); err != nil {
		return nil, err
	}
	return &t, nil
}

// DeleteChannelTemplate deletes a template (cannot delete built-in defaults).
func (c *SupabaseClient) DeleteChannelTemplate(ctx context.Context, workspaceID, templateID string) error {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(templateID) == "" {
		return ErrNotFound
	}
	// Check if it's a built-in default
	var isDefault bool
	err := c.pool.QueryRow(ctx, `SELECT is_default FROM channel_templates WHERE workspace_id = $1 AND id = $2`, workspaceID, templateID).Scan(&isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if isDefault {
		return fmt.Errorf("cannot delete built-in template")
	}
	tag, err := c.pool.Exec(ctx, `DELETE FROM channel_templates WHERE workspace_id = $1 AND id = $2`, workspaceID, templateID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ValidateTemplateConfig checks that a template config is valid.
func ValidateTemplateConfig(config ChannelTemplateConfig) error {
	if config.Layout != "card" && config.Layout != "list" {
		return fmt.Errorf("layout must be 'card' or 'list', got %q", config.Layout)
	}
	if strings.TrimSpace(config.Item) == "" {
		return fmt.Errorf("item template is required")
	}
	if config.Grouping != nil {
		validFields := map[string]bool{"category": true, "manufacturer": true, "dosage_form": true, "rx_required": true, "product_type": true}
		if !validFields[config.Grouping.ByField] {
			return fmt.Errorf("invalid grouping field: %s", config.Grouping.ByField)
		}
		validSorts := map[string]bool{"price_asc": true, "price_desc": true, "name": true, "updated_at": true}
		if config.Grouping.SortBy != "" && !validSorts[config.Grouping.SortBy] {
			return fmt.Errorf("invalid sort_by: %s", config.Grouping.SortBy)
		}
	}
	return nil
}
