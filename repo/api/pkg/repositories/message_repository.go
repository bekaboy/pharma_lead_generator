package repositories

import (
	"context"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/google/uuid"
)

// WorkspaceStats holds aggregated statistics for a workspace (API user).
type WorkspaceStats struct {
	PhonesTotal      int `json:"phones_total"`
	PhonesRegistered int `json:"phones_registered"`
	MessagesSent7d   int `json:"messages_sent_7d"`
	MessagesFailed7d int `json:"messages_failed_7d"`
	MessagesPending  int `json:"messages_pending"`
	OptOuts7d        int `json:"opt_outs_7d"`
	CsvFiles         int `json:"csv_files"`
	CsvContacts      int `json:"csv_contacts"`
}

// WebhookTestPayload represents one inbound webhook payload for testing.
type WebhookTestPayload struct {
	MessageID   string    `json:"message_id"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	Content     string    `json:"content"`
	WorkspaceID string    `json:"workspace_id"`
	ReceivedAt  time.Time `json:"received_at"`
}

// MessageRepository loads and persists an entities.Message
type MessageRepository interface {
	// Store a new entities.Message
	Store(ctx context.Context, message *entities.Message) error

	// Update a new entities.Message
	Update(ctx context.Context, message *entities.Message) error

	// Expire atomically marks an outstanding message as expired and returns false when another worker won the race.
	Expire(ctx context.Context, userID entities.UserID, messageID uuid.UUID, timestamp time.Time) (bool, error)

	// Cancel atomically marks an unsent message as cancelled and returns false when it can no longer be cancelled.
	Cancel(ctx context.Context, userID entities.UserID, messageID uuid.UUID, timestamp time.Time) (bool, error)

	// Retry atomically resets a failed or expired message for another send attempt.
	Retry(ctx context.Context, userID entities.UserID, messageID uuid.UUID, timestamp time.Time, expiresAt time.Time) (bool, error)

	// Load an entities.Message by ID
	Load(ctx context.Context, userID entities.UserID, messageID uuid.UUID) (*entities.Message, error)

	// Index entities.Message between 2 phone numbers
	Index(ctx context.Context, userID entities.UserID, owner string, contact string, params IndexParams) (*[]entities.Message, error)

	// LastMessage fetches the last message between an owner and a contact
	LastMessage(ctx context.Context, userID entities.UserID, owner string, contact string) (*entities.Message, error)

	// Search entities.Message for a user
	Search(ctx context.Context, userID entities.UserID, owners []string, types []entities.MessageType, statuses []entities.MessageStatus, params IndexParams) ([]*entities.Message, error)

	// GetBulkMessages fetches the last bulk message summaries for a user
	GetBulkMessages(ctx context.Context, userID entities.UserID, limit int) ([]*entities.BulkMessage, error)

	// GetOutstanding fetches an entities.Message which is outstanding
	GetOutstanding(ctx context.Context, userID entities.UserID, messageID uuid.UUID, phoneNumbers []string) (*entities.Message, error)

	// Delete an entities.Message by ID
	Delete(ctx context.Context, userID entities.UserID, messageID uuid.UUID) error

	// DeleteByOwnerAndContact deletes messages between an owner and a contact
	DeleteByOwnerAndContact(ctx context.Context, userID entities.UserID, owner string, contact string) error

	// DeleteAllForUser deletes all entities.Message for a user
	DeleteAllForUser(ctx context.Context, userID entities.UserID) error

	// IndexExpirationCandidates returns messages whose expiration time has passed.
	IndexExpirationCandidates(ctx context.Context, now time.Time, limit int) ([]*entities.Message, error)

	// IndexPendingWithoutNotification returns messages awaiting pickup that have no notification.
	IndexPendingWithoutNotification(ctx context.Context, createdBefore time.Time, limit int) ([]*entities.Message, error)

	// ClearExpiry disarms the expiry timer for a set of in-flight messages.
	ClearExpiry(ctx context.Context, userID entities.UserID, messageIDs []uuid.UUID) (int64, error)

	// SetExpiry re-arms the expiry timer for a set of in-flight messages.
	SetExpiry(ctx context.Context, userID entities.UserID, messageIDs []uuid.UUID, expiresAt time.Time) (int64, error)

	// GetWorkspaceStats returns aggregated statistics for a workspace.
	GetWorkspaceStats(ctx context.Context, userID entities.UserID) (*WorkspaceStats, error)

	// GetWebhookTest returns recent inbound webhook payloads for testing.
	GetWebhookTest(ctx context.Context, userID entities.UserID, limit int) ([]WebhookTestPayload, error)
}
