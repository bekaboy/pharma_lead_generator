package services

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Media is one stored file: an organisation's licence, or a product photo.
//
// The object itself lives in R2; this row records who it belongs to, which
// organisation it came from, and how it may be served.
type Media struct {
	ID         string
	CompanyID  string
	OwnerType  string
	OwnerID    string
	Kind       string
	FileName   string
	ObjectKey  string
	MIMEType   string
	SizeBytes  int64
	Public     bool
	ExpiresAt  *time.Time
	Caption    string
	UploadedBy int64
	CreatedAt  time.Time
}

// Owner types, matching the CHECK constraint in migration 005.
const (
	OwnerCompany  = "company"
	OwnerMedicine = "medicine"
)

// ErrMediaNotConfigured is returned when R2 credentials are absent. It is
// separate from a generic error so the handlers can tell the operator that
// uploads are unavailable rather than showing an AWS error.
var ErrMediaNotConfigured = errors.New("file storage is not configured; set R2_BUCKET and the R2 credentials")

const mediaColumns = `id, company_id, owner_type, owner_id, kind, file_name, object_key,
	mime_type, size_bytes, public, expires_at, caption, uploaded_by, created_at`

func scanMedia(row pgx.Row) (*Media, error) {
	var m Media
	if err := row.Scan(&m.ID, &m.CompanyID, &m.OwnerType, &m.OwnerID, &m.Kind,
		&m.FileName, &m.ObjectKey, &m.MIMEType, &m.SizeBytes, &m.Public,
		&m.ExpiresAt, &m.Caption, &m.UploadedBy, &m.CreatedAt); err != nil {
		return nil, err
	}
	return &m, nil
}

// NewUpload describes an incoming file.
type NewUpload struct {
	CompanyID  string
	OwnerType  string
	OwnerID    string
	Kind       string
	FileName   string
	MIMEType   string
	Data       []byte
	Public     bool
	ExpiresAt  *time.Time
	Caption    string
	UploadedBy int64
}

// StoreMedia validates an upload, writes it to R2, and records the row.
//
// The order matters: the object is written first and the row second, so a
// database failure leaves an orphaned object rather than a row pointing at
// nothing. An orphan is invisible and costs storage; a dangling row would show a
// broken image in the catalogue on every browse. If the row insert fails the
// object is deleted again, so neither state is left behind in the common case.
func (c *SupabaseClient) StoreMedia(ctx context.Context, r2 *R2Client, in NewUpload) (*Media, error) {
	if r2 == nil || !r2.isR2Configured() {
		return nil, ErrMediaNotConfigured
	}
	if in.CompanyID == "" {
		return nil, fmt.Errorf("company is required")
	}
	if in.OwnerID == "" {
		return nil, fmt.Errorf("owner is required")
	}
	if in.OwnerType != OwnerCompany && in.OwnerType != OwnerMedicine {
		return nil, fmt.Errorf("unknown owner type %q", in.OwnerType)
	}
	if !IsAllowedMIME(in.MIMEType) {
		return nil, fmt.Errorf("%s files are not accepted; send a PDF, PNG or JPEG", in.MIMEType)
	}

	size := int64(len(in.Data))
	limit := MaxMediaBytes
	if IsImageMIME(in.MIMEType) {
		limit = MaxImageBytes
	}
	if size == 0 {
		return nil, fmt.Errorf("the file is empty")
	}
	if size > limit {
		return nil, fmt.Errorf("the file is %d MB; the limit is %d MB",
			size>>20, limit>>20)
	}

	kind := in.Kind
	if kind == "" {
		kind = MediaKindFor(in.MIMEType)
	}
	if kind == "" {
		return nil, fmt.Errorf("%s files are not accepted", in.MIMEType)
	}

	key := BuildObjectKey(in.CompanyID, in.OwnerType, kind, in.MIMEType, randomHex(16))
	if err := r2.Put(ctx, key, in.Data, in.MIMEType); err != nil {
		return nil, err
	}

	name := SafeFileName(in.FileName)
	if name == "" {
		name = "upload." + ExtensionFor(in.MIMEType)
	}

	row := c.pool.QueryRow(ctx, `
		INSERT INTO media (company_id, owner_type, owner_id, kind, file_name, object_key,
		                   mime_type, size_bytes, public, expires_at, caption, uploaded_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING `+mediaColumns,
		in.CompanyID, in.OwnerType, in.OwnerID, kind, name, key,
		in.MIMEType, size, in.Public, in.ExpiresAt, strings.TrimSpace(in.Caption), in.UploadedBy)

	media, err := scanMedia(row)
	if err != nil {
		// The row did not land, so remove the object rather than leaking it.
		if delErr := r2.Delete(ctx, key); delErr != nil {
			// Nothing useful to do with this here; the orphan is harmless and
			// the operator can see it in the bucket.
			_ = delErr
		}
		return nil, fmt.Errorf("record media: %w", err)
	}

	// A product photo is the owner's image for that product; pointing the
	// denormalised column at it keeps the catalogue browse from a join.
	if in.OwnerType == OwnerMedicine && kind == KindProductImage {
		_, _ = c.pool.Exec(ctx,
			`UPDATE medicines SET image_media_id = $1 WHERE id = $2`, media.ID, in.OwnerID)
	}
	if in.OwnerType == OwnerCompany && kind == KindLicense {
		_, _ = c.pool.Exec(ctx,
			`UPDATE companies SET license_media_id = $1 WHERE id = $2`, media.ID, in.CompanyID)
	}

	return media, nil
}

// MediaByID returns one media row.
func (c *SupabaseClient) MediaByID(ctx context.Context, id string) (*Media, error) {
	m, err := scanMedia(c.pool.QueryRow(ctx,
		`SELECT `+mediaColumns+` FROM media WHERE id = $1`, id))
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	return m, err
}

// MediaForOwner lists the files attached to one company or product.
func (c *SupabaseClient) MediaForOwner(ctx context.Context, ownerType, ownerID string) ([]Media, error) {
	rows, err := c.pool.Query(ctx,
		`SELECT `+mediaColumns+` FROM media WHERE owner_type = $1 AND owner_id = $2 ORDER BY created_at DESC`,
		ownerType, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Media{}
	for rows.Next() {
		m, err := scanMedia(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// LicencesForCompany returns the licence documents on file.
func (c *SupabaseClient) LicencesForCompany(ctx context.Context, companyID string) ([]Media, error) {
	rows, err := c.pool.Query(ctx,
		`SELECT `+mediaColumns+` FROM media
		  WHERE company_id = $1 AND kind IN ('license','certificate') ORDER BY created_at DESC`,
		companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Media{}
	for rows.Next() {
		m, err := scanMedia(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

// DeleteMedia removes the row and the object, and clears the denormalised
// reference so the catalogue stops advertising an image that no longer exists.
//
// The row is cleared even if the object delete fails: the database is the thing
// the catalogue reads, and a stale pointer there is worse than an orphaned
// object in the bucket.
func (c *SupabaseClient) DeleteMedia(ctx context.Context, r2 *R2Client, id string, byAdmin int64) error {
	media, err := c.MediaByID(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	if _, err := c.pool.Exec(ctx, `DELETE FROM media WHERE id = $1`, id); err != nil {
		return err
	}

	if media.OwnerType == OwnerMedicine {
		_, _ = c.pool.Exec(ctx,
			`UPDATE medicines SET image_media_id = NULL WHERE image_media_id = $1`, id)
	}
	if media.OwnerType == OwnerCompany {
		_, _ = c.pool.Exec(ctx,
			`UPDATE companies SET license_media_id = NULL WHERE license_media_id = $1`, id)
	}

	if r2 != nil && r2.isR2Configured() && ValidObjectKey(media.ObjectKey) {
		_ = r2.Delete(ctx, media.ObjectKey)
	}

	c.audit(ctx, byAdmin, "media.delete", "media", id, map[string]any{"kind": media.Kind})
	return nil
}

// MediaURL returns a link suitable for showing in Telegram.
//
// Public objects go out through the public base; everything else is signed for a
// short window. The URL is minted on every call, so a link pasted into a chat
// expires rather than remaining a permanent way in to a licence.
func (c *SupabaseClient) MediaURL(ctx context.Context, r2 *R2Client, media *Media) (string, error) {
	if r2 == nil || !r2.isR2Configured() {
		return "", ErrMediaNotConfigured
	}
	return r2.publicURLFor(ctx, media.ObjectKey, media.Public)
}

// randomHex returns n bytes of randomness as lowercase hex.
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is unrecoverable; a predictable key would let one
		// upload overwrite another, so surface it rather than continuing.
		panic("crypto/rand unavailable: " + err.Error())
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 0, n*2)
	for _, c := range b {
		out = append(out, hex[c>>4], hex[c&0x0f])
	}
	return string(out)
}
