package services

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// R2Client stores uploaded files in a Cloudflare R2 bucket.
//
// R2 is S3-compatible, so the AWS SDK is used against an endpoint override
// rather than a bespoke HTTP client. The credentials are scoped to the bucket,
// which keeps a leaked key from reaching anything else in the account.
type R2Client struct {
	client    *s3.Client
	presigner *s3.PresignClient
	bucket    string
	// publicURL is the bucket's public base (an R2 custom domain or the
	// r2.dev development subdomain). It is only used for objects stored with
	// public = true; everything else goes out through a presigned URL.
	publicURL string
}

// NewR2Client builds a client from the R2_* environment values.
//
// The endpoint is passed with WithBaseEndpoint rather than the deprecated
// endpoint resolver: R2 ignores the region entirely ("auto"), and the modern
// option also applies to presigning, which is what the licence links depend on.
func NewR2Client(accountID, accessKey, secretKey, bucket, endpoint, publicURL string) (*R2Client, error) {
	accountID = strings.TrimSpace(accountID)
	accessKey = strings.TrimSpace(accessKey)
	secretKey = strings.TrimSpace(secretKey)
	bucket = strings.TrimSpace(bucket)
	endpoint = strings.TrimSpace(endpoint)

	switch {
	case accessKey == "" || secretKey == "":
		return nil, fmt.Errorf("R2 access key and secret are required")
	case bucket == "":
		return nil, fmt.Errorf("R2 bucket is required")
	case endpoint == "":
		if accountID == "" {
			return nil, fmt.Errorf("either an R2 endpoint or an account id is required")
		}
		endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", accountID)
	}
	// Trailing slashes make the SDK produce "//" in signed URLs, which R2
	// rejects with a signature mismatch that is very hard to read.
	endpoint = strings.TrimRight(endpoint, "/")

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("auto"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
		awsconfig.WithBaseEndpoint(endpoint),
	)
	if err != nil {
		return nil, fmt.Errorf("load r2 config: %w", err)
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		// R2 does not support virtual-hosted-style addressing.
		o.UsePathStyle = true
	})

	return &R2Client{
		client:    client,
		presigner: s3.NewPresignClient(client),
		bucket:    bucket,
		publicURL: strings.TrimRight(strings.TrimSpace(publicURL), "/"),
	}, nil
}

// Put stores an object and returns its key.
func (c *R2Client) Put(ctx context.Context, key string, data []byte, contentType string) error {
	_, err := c.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(c.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	return nil
}

// Get reads an object back.
func (c *R2Client) Get(ctx context.Context, key string) ([]byte, string, error) {
	result, err := c.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, "", fmt.Errorf("get %s: %w", key, err)
	}
	defer result.Body.Close()

	// Bounded: the read is capped at the same limit as the upload, so a
	// corrupted or replaced object cannot exhaust memory.
	data, err := io.ReadAll(io.LimitReader(result.Body, MaxMediaBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", key, err)
	}
	if int64(len(data)) > MaxMediaBytes {
		return nil, "", fmt.Errorf("%s is larger than the %d byte limit", key, MaxMediaBytes)
	}

	contentType := ""
	if result.ContentType != nil {
		contentType = *result.ContentType
	}
	return data, contentType, nil
}

// Delete removes an object. A missing key is not an error, so deleting twice is
// harmless.
func (c *R2Client) Delete(ctx context.Context, key string) error {
	_, err := c.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// PresignGet returns a time-limited read URL.
//
// Used for licences. A distributor's import permit is sensitive, so it is never
// served from a permanent public URL: the link is minted on demand and expires.
func (c *R2Client) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if expiry <= 0 {
		expiry = PresignExpiry
	}
	req, err := c.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", fmt.Errorf("presign get %s: %w", key, err)
	}
	return req.URL, nil
}

// PublicURL returns the public base URL for an object stored as public.
// It returns "" when no public base is configured, which callers must treat as
// "not publicly reachable" rather than falling back to a presigned link
// embedded in a permanent message.
func (c *R2Client) PublicURL(key string) string {
	if c.publicURL == "" {
		return ""
	}
	return c.publicURL + "/" + key
}

// PresignExpiry is how long a generated licence link stays valid. Long enough to
// open on a phone over a slow connection, short enough that a link pasted into
// a chat expires before it becomes a leak.
const PresignExpiry = 15 * time.Minute

// Media types the bot accepts.
//
// Images are for the catalogue and must render inside Telegram messages, so they
// are stored public. Documents are licences: PDF is the format a regulator
// issues, PNG/JPEG cover a photographed permit.
var (
	AllowedImageMIME = map[string]bool{
		"image/jpeg": true,
		"image/png":  true,
		"image/webp": true,
	}
	AllowedDocumentMIME = map[string]bool{
		"application/pdf": true,
		"image/png":       true,
		"image/jpeg":      true,
	}
)

// MaxMediaBytes is the upload ceiling.
//
// Telegram's bot API refuses to hand a bot a file larger than 20 MB through
// getFile, so anything above that could not be downloaded at all. Accepting it
// and failing at the download step would look to the operator like the upload
// succeeded.
const MaxMediaBytes int64 = 20 << 20 // 20 MiB

// MaxImageBytes is the tighter ceiling for product photography. Telegram's
// sendPhoto limit is 10 MB, and anything larger has to be recompressed before it
// can be shown inline anyway.
const MaxImageBytes int64 = 10 << 20

// IsAllowedMIME reports whether a content type may be stored at all.
func IsAllowedMIME(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	// A client may send "image/jpeg; charset=binary"; the parameters are not
	// part of the type.
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return AllowedImageMIME[ct] || AllowedDocumentMIME[ct]
}

// IsImageMIME reports whether a content type is a displayable image.
func IsImageMIME(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return AllowedImageMIME[ct]
}

// MediaKindFor classifies an upload into the media.kind values from migration
// 005, or "" when the type is not accepted.
func MediaKindFor(contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch {
	case AllowedImageMIME[ct]:
		return KindProductImage
	case ct == "application/pdf":
		return KindLicense
	default:
		return ""
	}
}

// Media kinds, matching the CHECK constraint in migration 005.
const (
	KindLicense           = "license"
	KindCertificate       = "certificate"
	KindProductImage      = "product_image"
	KindProductImageThumb = "product_image_thumb"
	KindOther             = "other"
)

// SafeFileName strips a user-supplied filename down to something display-safe.
//
// The name is never used to build a storage key, so this is about presentation
// and about not letting a crafted name break a header or a Markdown message
// later. Path separators, traversal sequences and control characters are removed
// rather than escaped so the result is always safe to log or echo.
func SafeFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}

	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			// Control characters, including the newline and CR that would let a
			// filename forge extra lines in a Telegram message.
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' ||
			r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}

	cleaned := strings.TrimSpace(b.String())
	// Collapse any ".." that survived, so a name cannot read as traversal even
	// if it is ever concatenated by a caller that should not.
	for strings.Contains(cleaned, "..") {
		cleaned = strings.ReplaceAll(cleaned, "..", ".")
	}
	cleaned = strings.Trim(cleaned, ".")
	if cleaned == "" {
		return ""
	}
	if len(cleaned) > 120 {
		cleaned = cleaned[:120]
	}
	return cleaned
}

// ExtensionFor returns the file extension implied by a content type, without a
// leading dot. The content type is authoritative because the uploader's filename
// cannot be trusted to match its contents.
func ExtensionFor(contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	switch ct {
	case "application/pdf":
		return "pdf"
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	default:
		return "bin"
	}
}

// BuildObjectKey produces the R2 key for a stored object.
//
// The key is derived from the owning company, the date and a fresh uuid. It
// deliberately never contains the uploader's filename: two organisations
// uploading "license.pdf" would otherwise collide, and a crafted name would be a
// path-traversal foothold. The display name is stored separately in media.
func BuildObjectKey(companyID, ownerType, kind, contentType string, uniqueID string) string {
	now := time.Now().UTC()
	return fmt.Sprintf("media/%s/%s/%s/%04d/%02d/%s.%s",
		companyID, ownerType, kind, now.Year(), int(now.Month()),
		uniqueID, ExtensionFor(contentType))
}

// ValidObjectKey guards against a stored key being something other than the
// shape BuildObjectKey produces, which would let a corrupted row direct a read
// or a presign at an arbitrary key in the bucket.
func ValidObjectKey(key string) bool {
	if key == "" || !strings.HasPrefix(key, "media/") {
		return false
	}
	if strings.Contains(key, "..") || strings.Contains(key, "//") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(key, "media/"), "/")
	return len(parts) == 6
}

// isR2Configured reports whether media can be stored at all, so the handlers can
// say so plainly instead of failing at upload time with a credentials error.
func (c *R2Client) isR2Configured() bool {
	return c != nil && c.bucket != ""
}

// publicURLFor returns a displayable URL for an object, preferring the public
// base and falling back to a short-lived presigned link.
func (c *R2Client) publicURLFor(ctx context.Context, key string, public bool) (string, error) {
	if !c.isR2Configured() {
		return "", ErrMediaNotConfigured
	}
	if !ValidObjectKey(key) {
		return "", fmt.Errorf("refusing to sign an unexpected object key")
	}
	if public {
		if u := c.PublicURL(key); u != "" {
			if _, err := url.Parse(u); err == nil {
				return u, nil
			}
		}
	}
	return c.PresignGet(ctx, key, PresignExpiry)
}
