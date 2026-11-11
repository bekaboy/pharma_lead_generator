package repositories

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/NdoleStudio/httpsms/pkg/entities"
)

// PhoneNotificationRepository loads and persists an entities.PhoneNotification
type PhoneNotificationRepository interface {
	// Schedule a new entities.PhoneNotification
	Schedule(ctx context.Context, messagesPerMinute uint, schedule *entities.MessageSendSchedule, notification *entities.PhoneNotification) error

	// ScheduleExact stores a phone notification with a fixed ScheduledAt time,
	// bypassing rate-limit and schedule window logic.
	ScheduleExact(ctx context.Context, notification *entities.PhoneNotification) error

	// UpdateStatus of a notification
	UpdateStatus(ctx context.Context, notificationID uuid.UUID, status entities.PhoneNotificationStatus) error

	// DeleteAllForUser deletes all entities.PhoneNotification for a user
	DeleteAllForUser(ctx context.Context, userID entities.UserID) error

	// DeleteByMessageID deletes entities.PhoneNotification for a message and user
	DeleteByMessageID(ctx context.Context, userID entities.UserID, messageID uuid.UUID) error

	// CancelByMessageID cancels pending notifications for a message.
	CancelByMessageID(ctx context.Context, userID entities.UserID, messageID uuid.UUID, reason string) error

	// ClaimDue atomically claims due pending notifications for processing.
	// bulkInFlight caps how many bulk messages may be outstanding on a single
	// phone; 0 disables the cap.
	ClaimDue(ctx context.Context, now time.Time, limit int, bulkInFlight int, workerID string) ([]entities.PhoneNotification, error)

	// MarkSent marks a claimed notification as successfully sent.
	MarkSent(ctx context.Context, notificationID uuid.UUID, sentAt time.Time) error

	// MarkRetry releases a claimed notification and schedules a retry.
	MarkRetry(ctx context.Context, notificationID uuid.UUID, scheduledAt time.Time, lastError string) error

	// MarkFailed marks a claimed notification as permanently failed.
	MarkFailed(ctx context.Context, notificationID uuid.UUID, lastError string) error

	// MarkCancelled marks a claimed notification as no longer needed.
	MarkCancelled(ctx context.Context, notificationID uuid.UUID, reason string) error

	// RecoverStale releases processing notifications whose worker lock is stale.
	RecoverStale(ctx context.Context, staleBefore time.Time) (int64, error)

	// CountPending returns the number of notifications waiting to be sent.
	CountPending(ctx context.Context) (int64, error)
}
