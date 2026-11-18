package entities

import (
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

// BulkCSVFile is a saved, editable CSV message batch.
type BulkCSVFile struct {
	ID               uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey" example:"32343a19-da5e-4b1b-a767-3298a73703cb"`
	UserID           UserID         `json:"user_id" gorm:"type:string;index:idx_bulk_csv_files_user" example:"WB7DRDWrJZRGbYrv2CKGkqbzvqdC"`
	Name             string         `json:"name" example:"October broadcast"`
	OriginalFilename string         `json:"original_filename" example:"october.csv"`
	DefaultSender    string         `json:"default_sender" example:"+18005550199"`
	DefaultContent   string         `json:"default_content" example:"Hello from httpSMS"`
	Status           string         `json:"status" gorm:"default:draft" example:"draft"`
	Revision         uint           `json:"revision" gorm:"default:1" example:"1"`
	RowCount         int            `json:"row_count" example:"295"`
	ValidCount       int            `json:"valid_count" example:"295"`
	InvalidCount     int            `json:"invalid_count" example:"0"`
	SourceHeaders    pq.StringArray `json:"source_headers" gorm:"type:text[]" swaggertype:"array,string"`
	Warnings         pq.StringArray `json:"warnings" gorm:"type:text[]" swaggertype:"array,string"`
	LastSentAt       *time.Time     `json:"last_sent_at,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	DeletedAt        gorm.DeletedAt `json:"-" gorm:"index"`

	Rows []BulkCSVRow `json:"rows,omitempty" gorm:"foreignKey:FileID;constraint:OnDelete:CASCADE"`

	// ActiveSend is populated by the API for the file library. It is the current
	// queued, sending or paused send for this file, if any. It is never persisted.
	ActiveSend *BulkCSVSend `json:"active_send,omitempty" gorm:"-"`
}

// BulkCSVRow is one recipient row in a saved CSV file.
type BulkCSVRow struct {
	ID                uuid.UUID         `json:"id" gorm:"type:uuid;primaryKey"`
	FileID            uuid.UUID         `json:"file_id" gorm:"type:uuid;index:idx_bulk_csv_rows_file_position,priority:1"`
	Position          int               `json:"position" gorm:"index:idx_bulk_csv_rows_file_position,priority:2"`
	PhoneNumber       string            `json:"phone_number" gorm:"index:idx_bulk_csv_rows_phone" example:"+18005550100"`
	Sender            string            `json:"sender" example:"+18005550199"`
	ContentOverride   *string           `json:"content_override,omitempty" example:"Hello Alice"`
	SendAt            *time.Time        `json:"send_at,omitempty"`
	AttachmentURLs    pq.StringArray    `json:"attachment_urls" gorm:"type:text[]" swaggertype:"array,string"`
	Extra             map[string]string `json:"extra,omitempty" gorm:"type:jsonb;serializer:json"`
	IsNew             bool              `json:"is_new"`
	ValidationError   string            `json:"validation_error,omitempty"`
	OriginalRowNumber *int              `json:"original_row_number,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// BulkCSVFileSummary is the contact-library view of one saved file.
type BulkCSVFileSummary struct {
	ID                      uuid.UUID      `json:"id"`
	Name                    string         `json:"name"`
	OriginalFilename        string         `json:"original_filename"`
	Status                  string         `json:"status"`
	RowCount                int            `json:"row_count"`
	ValidCount              int            `json:"valid_count"`
	InvalidCount            int            `json:"invalid_count"`
	UniqueCount             int            `json:"unique_count"`
	DuplicateCount          int            `json:"duplicate_count"`
	CrossFileDuplicateCount int            `json:"cross_file_duplicate_count"`
	ContentOverrideCount    int            `json:"content_override_count"`
	HasContent              bool           `json:"has_content"`
	ContactColumn           string         `json:"contact_column"`
	ContentColumn           string         `json:"content_column"`
	DefaultSender           string         `json:"default_sender"`
	ContentPreview          string         `json:"content_preview"`
	LastSentAt              *time.Time     `json:"last_sent_at,omitempty"`
	UpdatedAt               time.Time      `json:"updated_at"`
	SourceHeaders           pq.StringArray `json:"-" gorm:"type:text[]"`
	DefaultContent          string         `json:"-"`
}

// BulkCSVContactLocation identifies one row that contains a contact.
type BulkCSVContactLocation struct {
	FileID   uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Position int       `json:"position"`
}

// BulkCSVSnapshotRow is the immutable content captured when a batch is sent.
type BulkCSVSnapshotRow struct {
	Position       int        `json:"position"`
	PhoneNumber    string     `json:"phone_number"`
	Sender         string     `json:"sender"`
	Content        string     `json:"content"`
	SendAt         *time.Time `json:"send_at,omitempty"`
	AttachmentURLs []string   `json:"attachment_urls,omitempty"`
}

// BulkCSVSend records one send attempt for a saved CSV file.
type BulkCSVSend struct {
	ID             uuid.UUID            `json:"id" gorm:"type:uuid;primaryKey"`
	FileID         uuid.UUID            `json:"file_id" gorm:"type:uuid;index:idx_bulk_csv_sends_file"`
	UserID         UserID               `json:"user_id" gorm:"type:string;index:idx_bulk_csv_sends_user;uniqueIndex:idx_bulk_csv_sends_user_key,priority:1"`
	RequestID      string               `json:"request_id" gorm:"uniqueIndex"`
	IdempotencyKey string               `json:"idempotency_key" gorm:"uniqueIndex:idx_bulk_csv_sends_user_key,priority:2"`
	Status         string               `json:"status" gorm:"default:queued"`
	Total          int                  `json:"total"`
	Queued         int                  `json:"queued"`
	Failed         int                  `json:"failed"`
	Scheduled      int                  `json:"scheduled"`
	Suppressed     int                  `json:"suppressed"`
	Sent           int                  `json:"sent"`
	Delivered      int                  `json:"delivered"`
	Expired        int                  `json:"expired"`
	Cancelled      int                  `json:"cancelled"`
	Snapshot       []BulkCSVSnapshotRow `json:"snapshot" gorm:"type:jsonb;serializer:json"`
	CreatedAt      time.Time            `json:"created_at"`
	CompletedAt    *time.Time           `json:"completed_at,omitempty"`

	// Pause/resume metadata. PauseReason is one of manual, stalled or failures.
	PauseReason         string     `json:"pause_reason,omitempty"`
	PausedAt            *time.Time `json:"paused_at,omitempty"`
	LastProgressAt      *time.Time `json:"last_progress_at,omitempty"`
	PausedNotifiedAt    *time.Time `json:"paused_notified_at,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	// Remaining is the number of recipients that have not been sent yet:
	// queued + submitting + scheduled + sending + failed + expired.
	Remaining int `json:"remaining"`
}

// BulkCSVSendRecipient is one recipient in an asynchronous bulk CSV send.
type BulkCSVSendRecipient struct {
	ID             uuid.UUID      `json:"id" gorm:"type:uuid;primaryKey"`
	SendID         uuid.UUID      `json:"send_id" gorm:"type:uuid;uniqueIndex:idx_bulk_csv_send_recipients_send_position,priority:1;index:idx_bulk_csv_send_recipients_send_status,priority:1"`
	UserID         UserID         `json:"user_id" gorm:"type:string;index:idx_bulk_csv_send_recipients_user_status,priority:1"`
	FileID         uuid.UUID      `json:"file_id" gorm:"type:uuid;index:idx_bulk_csv_send_recipients_file"`
	Position       int            `json:"position" gorm:"uniqueIndex:idx_bulk_csv_send_recipients_send_position,priority:2"`
	PhoneNumber    string         `json:"phone_number" gorm:"index:idx_bulk_csv_send_recipients_phone"`
	Sender         string         `json:"sender"`
	Content        string         `json:"content"`
	SendAt         *time.Time     `json:"send_at,omitempty"`
	AttachmentURLs pq.StringArray `json:"attachment_urls" gorm:"type:text[]" swaggertype:"array,string"`
	Status         string         `json:"status" gorm:"default:queued;index:idx_bulk_csv_send_recipients_user_status,priority:2;index:idx_bulk_csv_send_recipients_send_status,priority:2;index:idx_bulk_csv_send_recipients_status_scheduled,priority:1"`
	ScheduledAt    *time.Time     `json:"scheduled_at,omitempty" gorm:"index:idx_bulk_csv_send_recipients_status_scheduled,priority:2"`
	MessageID      *uuid.UUID     `json:"message_id,omitempty" gorm:"type:uuid;index:idx_bulk_csv_send_recipients_message"`
	Generation     uint           `json:"generation" gorm:"default:0"`
	Attempts       uint           `json:"attempts" gorm:"default:0"`
	LastError      string         `json:"last_error,omitempty"`
	LockedAt       *time.Time     `json:"locked_at,omitempty"`
	LockedBy       string         `json:"locked_by,omitempty"`
	SentAt         *time.Time     `json:"sent_at,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// BulkCSVRecipientClaim reserves a recipient phone number for one saved CSV file.
type BulkCSVRecipientClaim struct {
	ID          uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	UserID      UserID    `json:"user_id" gorm:"type:string;uniqueIndex:idx_bulk_csv_claims_user_phone,priority:1"`
	PhoneNumber string    `json:"phone_number" gorm:"uniqueIndex:idx_bulk_csv_claims_user_phone,priority:2"`
	FileID      uuid.UUID `json:"file_id" gorm:"type:uuid;index:idx_bulk_csv_claims_file"`
	RowID       uuid.UUID `json:"row_id" gorm:"type:uuid"`
	CreatedAt   time.Time `json:"created_at"`
}

// BulkOptOut is a recipient who must not receive bulk messages.
type BulkOptOut struct {
	ID          uuid.UUID `json:"id" gorm:"type:uuid;primaryKey"`
	UserID      UserID    `json:"user_id" gorm:"type:string;uniqueIndex:idx_bulk_opt_outs_user_phone,priority:1"`
	PhoneNumber string    `json:"phone_number" gorm:"uniqueIndex:idx_bulk_opt_outs_user_phone,priority:2"`
	Reason      string    `json:"reason"`
	Source      string    `json:"source"`
	CreatedAt   time.Time `json:"created_at"`
}

const (
	BulkCSVStatusDraft    = "draft"
	BulkCSVStatusReady    = "ready"
	BulkCSVStatusSending  = "sending"
	BulkCSVStatusPaused   = "paused"
	BulkCSVStatusSent     = "sent"
	BulkCSVStatusArchived = "archived"

	BulkCSVSendStatusQueued    = "queued"
	BulkCSVSendStatusSending   = "sending"
	BulkCSVSendStatusPaused    = "paused"
	BulkCSVSendStatusCancelled = "cancelled"
	BulkCSVSendStatusCompleted = "completed"
	BulkCSVSendStatusPartial   = "partial"
	BulkCSVSendStatusFailed    = "failed"

	BulkCSVRecipientStatusQueued     = "queued"
	BulkCSVRecipientStatusSubmitting = "submitting"
	BulkCSVRecipientStatusScheduled  = "scheduled"
	BulkCSVRecipientStatusSending    = "sending"
	BulkCSVRecipientStatusSent       = "sent"
	BulkCSVRecipientStatusDelivered  = "delivered"
	BulkCSVRecipientStatusFailed     = "failed"
	BulkCSVRecipientStatusExpired    = "expired"
	BulkCSVRecipientStatusCancelled  = "cancelled"
)
