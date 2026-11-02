package entities

import (
	"time"

	"github.com/google/uuid"
)

const (
	// PhoneNotificationStatusPending is the status when a notification is scheduled to be sent
	PhoneNotificationStatusPending = "pending"
	// PhoneNotificationStatusSent is the status when a notification has been sent
	PhoneNotificationStatusSent = "sent"
	// PhoneNotificationStatusFailed is the status when a notification could not be sent.
	PhoneNotificationStatusFailed = "failed"
	// PhoneNotificationStatusProcessing is the status when a worker has claimed a notification.
	PhoneNotificationStatusProcessing = "processing"
	// PhoneNotificationStatusCancelled is the status when a notification is no longer needed.
	PhoneNotificationStatusCancelled = "cancelled"
)

// PhoneNotificationStatus is the status of a phone notification
type PhoneNotificationStatus string

// PhoneNotification represents an FCM notification to a mobile phone
type PhoneNotification struct {
	ID          uuid.UUID  `json:"id" gorm:"primaryKey;type:uuid;"`
	MessageID   uuid.UUID  `json:"message_id" gorm:"index:idx_phone_notifications_message,priority:2"`
	UserID      UserID     `json:"user_id"`
	PhoneID     uuid.UUID  `json:"phone_id" gorm:"index:idx_phone_notifications_phone_scheduled,priority:1"`
	Status      string     `json:"status" gorm:"index:idx_phone_notifications_status_scheduled,priority:1;index:idx_phone_notifications_message,priority:1"`
	ScheduledAt time.Time  `json:"scheduled_at" gorm:"index:idx_phone_notifications_status_scheduled,priority:2;index:idx_phone_notifications_phone_scheduled,priority:2"`
	Attempts    uint       `json:"attempts" gorm:"default:0"`
	LastError   string     `json:"last_error"`
	LockedAt    *time.Time `json:"locked_at"`
	LockedBy    string     `json:"locked_by"`
	SentAt      *time.Time `json:"sent_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}
