package services

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"strconv"
	"strings"
	"time"
)

type OrgReport struct {
	CompanyID        string
	CompanyName      string
	OrgType          string
	Status           string
	Location         string
	Phone            string
	Email            string
	Website          string
	TINNumber        string
	LicenseNumber    string
	LicenseType      string
	LicenseIssuedAt  *time.Time
	LicenseExpiresAt *time.Time
	ProfileComplete  bool
	PromotionsPaused bool
	CreatedAt        time.Time
	GeneratedAt      time.Time

	ContactsTotal     int
	ContactsOptedIn   int
	TelegramReachable int
	TelegramOptedIn   int
	ConsentWithdrawn  int
	Leads             int
	Replies           int
	ChannelPosts      int
	LicenceDocuments  int
	ProductsTotal     int
	Medicines         int
	Equipment         int
	General           int
	Draft             int
	Submitted         int
	Approved          int
	Rejected          int
	WithPrice         int
	WithoutPrice      int
	InStock           int
	OutOfStock        int
	WithImage         int
	MissingImage      int
	Expired           int
	Expiring30        int
	Expiring90        int
	TopCategories     []CategoryCount
}

type CategoryCount struct {
	Name  string
	Count int
}

type ReportProduct struct {
	Name            string
	ProductType     string
	Category        string
	Unit            string
	Brand           string
	GenericName     string
	Strength        string
	DosageForm      string
	Manufacturer    string
	PackSize        string
	RXRequired      bool
	Price           float64
	BulkPrice       float64
	BulkMinQty      int
	StockQty        int
	UnitsPerBox     int
	BoxesPerCarton  int
	ExpiryDate      *time.Time
	OriginCountry   string
	EquipmentName   string
	EquipmentInfo   string
	HasImage        bool
	PromotionStatus string
	Notes           string
}

func (c *SupabaseClient) OrgReportFor(ctx context.Context, companyID string) (*OrgReport, error) {
	var r OrgReport
	err := c.pool.QueryRow(ctx, `
		WITH company AS (
			SELECT co.id, co.name, COALESCE(co.org_type,'') AS org_type,
			       COALESCE(co.status,'') AS status, COALESCE(co.location,'') AS location,
			       COALESCE(co.phone,'') AS phone, COALESCE(co.email,'') AS email,
			       COALESCE(co.website,'') AS website, COALESCE(co.tin_number,'') AS tin_number,
			       COALESCE(co.license_number,'') AS license_number,
			       COALESCE(co.license_type,'') AS license_type,
			       co.license_issued_at, co.license_expires_at,
			       COALESCE(co.profile_complete,false) AS profile_complete,
			       COALESCE(co.promotions_paused,false) AS promotions_paused,
			       co.created_at
			  FROM companies co
			 WHERE co.id = $1 AND co.deleted_at IS NULL
		),
		contacts AS (
			SELECT count(*) AS total,
			       count(*) FILTER (WHERE COALESCE(b.opt_in,false)) AS opted_in,
			       count(*) FILTER (WHERE b.telegram_chat_id IS NOT NULL) AS telegram_reachable,
			       count(*) FILTER (WHERE COALESCE(b.telegram_opt_in,false)) AS telegram_opted_in
			  FROM buyers b
			 WHERE b.company_id = $1
		),
		events AS (
			SELECT count(*) FILTER (WHERE ce.event_type IN ($2,$3,$4)) AS leads,
			       count(*) FILTER (WHERE ce.event_type = $5) AS replies,
			       count(*) FILTER (WHERE ce.event_type = $6) AS optouts
			  FROM customer_events ce
			 WHERE ce.company_id = $1
		),
		posts AS (
			SELECT count(*) AS channel_posts
			  FROM channel_posts p
			 WHERE p.company_id = $1
		),
		media_counts AS (
			SELECT count(*) AS licence_documents
			  FROM media m
			 WHERE m.company_id = $1 AND m.kind IN ('license','certificate')
		),
		products AS (
			SELECT count(*) AS total,
			       count(*) FILTER (WHERE COALESCE(m.product_type,'medicine') = 'medicine') AS medicines,
			       count(*) FILTER (WHERE COALESCE(m.product_type,'medicine') = 'equipment') AS equipment,
			       count(*) FILTER (WHERE COALESCE(m.product_type,'medicine') = 'general') AS general,
			       count(*) FILTER (WHERE COALESCE(m.promotion_status,'draft') = 'draft') AS draft,
			       count(*) FILTER (WHERE COALESCE(m.promotion_status,'draft') = 'submitted') AS submitted,
			       count(*) FILTER (WHERE COALESCE(m.promotion_status,'draft') = 'approved') AS approved,
			       count(*) FILTER (WHERE COALESCE(m.promotion_status,'draft') = 'rejected') AS rejected,
			       count(*) FILTER (WHERE COALESCE(m.price,0) > 0) AS with_price,
			       count(*) FILTER (WHERE COALESCE(m.price,0) <= 0) AS without_price,
			       count(*) FILTER (WHERE COALESCE(m.stock_qty,0) > 0) AS in_stock,
			       count(*) FILTER (WHERE COALESCE(m.stock_qty,0) <= 0) AS out_of_stock,
			       count(*) FILTER (WHERE m.image_media_id IS NOT NULL) AS with_image,
			       count(*) FILTER (WHERE m.image_media_id IS NULL) AS missing_image,
			       count(*) FILTER (WHERE m.expiry_date < CURRENT_DATE) AS expired,
			       count(*) FILTER (WHERE m.expiry_date >= CURRENT_DATE AND m.expiry_date <= CURRENT_DATE + 30) AS expiring_30,
			       count(*) FILTER (WHERE m.expiry_date > CURRENT_DATE + 30 AND m.expiry_date <= CURRENT_DATE + 90) AS expiring_90
			  FROM medicines m
			 WHERE m.company_id = $1
		)
		SELECT c.id::text, c.name, c.org_type, c.status, c.location, c.phone, c.email,
		       c.website, c.tin_number, c.license_number, c.license_type,
		       c.license_issued_at, c.license_expires_at, c.profile_complete,
		       c.promotions_paused, c.created_at,
		       ct.total, ct.opted_in, ct.telegram_reachable, ct.telegram_opted_in,
		       e.leads, e.replies, e.optouts, p.channel_posts, md.licence_documents,
		       pr.total, pr.medicines, pr.equipment, pr.general,
		       pr.draft, pr.submitted, pr.approved, pr.rejected,
		       pr.with_price, pr.without_price, pr.in_stock, pr.out_of_stock,
		       pr.with_image, pr.missing_image, pr.expired, pr.expiring_30, pr.expiring_90
		  FROM company c
		  CROSS JOIN contacts ct
		  CROSS JOIN events e
		  CROSS JOIN posts p
		  CROSS JOIN media_counts md
		  CROSS JOIN products pr
	`, companyID,
		EventQuoteRequested, EventCallbackRequested, EventInterest,
		EventReplyReceived, EventConsentWithdrawn,
	).Scan(
		&r.CompanyID, &r.CompanyName, &r.OrgType, &r.Status, &r.Location,
		&r.Phone, &r.Email, &r.Website, &r.TINNumber, &r.LicenseNumber,
		&r.LicenseType, &r.LicenseIssuedAt, &r.LicenseExpiresAt,
		&r.ProfileComplete, &r.PromotionsPaused, &r.CreatedAt,
		&r.ContactsTotal, &r.ContactsOptedIn, &r.TelegramReachable, &r.TelegramOptedIn,
		&r.Leads, &r.Replies, &r.ConsentWithdrawn, &r.ChannelPosts, &r.LicenceDocuments,
		&r.ProductsTotal, &r.Medicines, &r.Equipment, &r.General,
		&r.Draft, &r.Submitted, &r.Approved, &r.Rejected,
		&r.WithPrice, &r.WithoutPrice, &r.InStock, &r.OutOfStock,
		&r.WithImage, &r.MissingImage, &r.Expired, &r.Expiring30, &r.Expiring90,
	)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	rows, err := c.pool.Query(ctx, `
		SELECT COALESCE(category,''), count(*)
		  FROM medicines
		 WHERE company_id = $1 AND COALESCE(category,'') <> ''
		 GROUP BY 1
		 ORDER BY count(*) DESC, 1 ASC
		 LIMIT 5
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item CategoryCount
		if err := rows.Scan(&item.Name, &item.Count); err != nil {
			return nil, err
		}
		r.TopCategories = append(r.TopCategories, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &r, nil
}

func (c *SupabaseClient) ReportProducts(ctx context.Context, companyID string) ([]ReportProduct, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT m.name, COALESCE(m.product_type,'medicine'), COALESCE(m.category,''),
		       COALESCE(m.unit,''), COALESCE(m.brand,''), COALESCE(m.generic_name,''),
		       COALESCE(m.strength,''), COALESCE(m.dosage_form,''),
		       COALESCE(m.manufacturer,''), COALESCE(m.pack_size,''),
		       COALESCE(m.rx_required,false), COALESCE(m.price,0),
		       COALESCE(m.bulk_price,0), COALESCE(m.bulk_min_qty,0),
		       COALESCE(m.stock_qty,0), COALESCE(m.units_per_box,0),
		       COALESCE(m.boxes_per_carton,0), m.expiry_date,
		       COALESCE(m.origin_country,''), COALESCE(m.equipment_name,''),
		       COALESCE(m.equipment_info,''), m.image_media_id IS NOT NULL,
		       COALESCE(m.promotion_status,'draft'), COALESCE(m.notes,'')
		  FROM medicines m
		 WHERE m.company_id = $1
		 ORDER BY COALESCE(m.category,''), m.name
		 LIMIT $2
	`, companyID, MaxCatalogueLoad)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ReportProduct
	for rows.Next() {
		var p ReportProduct
		if err := rows.Scan(
			&p.Name, &p.ProductType, &p.Category, &p.Unit, &p.Brand,
			&p.GenericName, &p.Strength, &p.DosageForm, &p.Manufacturer,
			&p.PackSize, &p.RXRequired, &p.Price, &p.BulkPrice,
			&p.BulkMinQty, &p.StockQty, &p.UnitsPerBox, &p.BoxesPerCarton,
			&p.ExpiryDate, &p.OriginCountry, &p.EquipmentName, &p.EquipmentInfo,
			&p.HasImage, &p.PromotionStatus, &p.Notes,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func OrgReportCSV(r *OrgReport) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil organisation report")
	}
	rows := [][]string{
		{
			"organisation", "status", "org_type", "location", "phone", "email",
			"website", "tin", "license_number", "license_type",
			"license_expires_at", "profile_complete", "promotions_paused",
			"created_at", "contacts_total", "contacts_opted_in",
			"telegram_reachable", "telegram_opted_in", "consent_withdrawn",
			"leads", "replies", "channel_posts", "licence_documents",
			"products_total", "medicines", "equipment", "general", "draft",
			"submitted", "approved", "rejected", "with_price", "without_price",
			"in_stock", "out_of_stock", "with_image", "missing_image",
			"expiring_30", "expiring_90", "expired", "top_categories",
		},
		{
			r.CompanyName, r.Status, OrgTypeLabel(r.OrgType), r.Location,
			r.Phone, r.Email, r.Website, r.TINNumber, r.LicenseNumber,
			r.LicenseType, dateValue(r.LicenseExpiresAt), yesNo(r.ProfileComplete),
			yesNo(r.PromotionsPaused), dateValue(&r.CreatedAt),
			strconv.Itoa(r.ContactsTotal), strconv.Itoa(r.ContactsOptedIn),
			strconv.Itoa(r.TelegramReachable), strconv.Itoa(r.TelegramOptedIn),
			strconv.Itoa(r.ConsentWithdrawn), strconv.Itoa(r.Leads),
			strconv.Itoa(r.Replies), strconv.Itoa(r.ChannelPosts),
			strconv.Itoa(r.LicenceDocuments), strconv.Itoa(r.ProductsTotal),
			strconv.Itoa(r.Medicines), strconv.Itoa(r.Equipment),
			strconv.Itoa(r.General), strconv.Itoa(r.Draft),
			strconv.Itoa(r.Submitted), strconv.Itoa(r.Approved),
			strconv.Itoa(r.Rejected), strconv.Itoa(r.WithPrice),
			strconv.Itoa(r.WithoutPrice), strconv.Itoa(r.InStock),
			strconv.Itoa(r.OutOfStock), strconv.Itoa(r.WithImage),
			strconv.Itoa(r.MissingImage), strconv.Itoa(r.Expiring30),
			strconv.Itoa(r.Expiring90), strconv.Itoa(r.Expired),
			topCategoriesValue(r.TopCategories),
		},
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(rows); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func OrgReportProductsCSV(products []ReportProduct) ([]byte, error) {
	rows := [][]string{{
		"name", "product_type", "category", "unit", "brand", "generic_name",
		"strength", "dosage_form", "manufacturer", "pack_size", "rx_required",
		"price", "bulk_price", "bulk_min_qty", "stock_qty", "units_per_box",
		"boxes_per_carton", "expiry_date", "origin_country", "equipment_name",
		"equipment_info", "has_image", "status", "notes",
	}}
	for _, p := range products {
		rows = append(rows, []string{
			p.Name, ProductTypeLabel(p.ProductType), p.Category, p.Unit,
			p.Brand, p.GenericName, p.Strength, p.DosageForm, p.Manufacturer,
			p.PackSize, strconv.FormatBool(p.RXRequired),
			strconv.FormatFloat(p.Price, 'f', 2, 64),
			strconv.FormatFloat(p.BulkPrice, 'f', 2, 64),
			strconv.Itoa(p.BulkMinQty), strconv.Itoa(p.StockQty),
			strconv.Itoa(p.UnitsPerBox), strconv.Itoa(p.BoxesPerCarton),
			dateValue(p.ExpiryDate), p.OriginCountry, p.EquipmentName,
			p.EquipmentInfo, yesNo(p.HasImage), p.PromotionStatus, p.Notes,
		})
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(rows); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func dateValue(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func topCategoriesValue(items []CategoryCount) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, item.Name+" ("+strconv.Itoa(item.Count)+")")
	}
	return strings.Join(parts, "; ")
}
