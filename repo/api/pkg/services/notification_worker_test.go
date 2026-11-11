package services

import (
	"testing"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/stretchr/testify/assert"
)

func TestShouldCancelNotification_ExpiredMessageWithAttemptsRemaining_IsRetried(t *testing.T) {
	message := &entities.Message{
		Status:           entities.MessageStatusExpired,
		SendAttemptCount: 1,
		MaxSendAttempts:  3,
	}

	assert.False(t, shouldCancelNotification(message))
}

func TestShouldCancelNotification_ExpiredMessageWithoutAttemptsRemaining_IsCancelled(t *testing.T) {
	message := &entities.Message{
		Status:           entities.MessageStatusExpired,
		SendAttemptCount: 3,
		MaxSendAttempts:  3,
	}

	assert.True(t, shouldCancelNotification(message))
}

func TestShouldCancelNotification_ExpiredMessageWithoutConfiguredAttempts_IsCancelled(t *testing.T) {
	message := &entities.Message{
		Status:           entities.MessageStatusExpired,
		SendAttemptCount: 0,
		MaxSendAttempts:  0,
	}

	assert.True(t, shouldCancelNotification(message))
}

func TestShouldCancelNotification_TerminalStatuses_AreCancelled(t *testing.T) {
	statuses := []entities.MessageStatus{
		entities.MessageStatusSent,
		entities.MessageStatusDelivered,
		entities.MessageStatusFailed,
		entities.MessageStatusCancelled,
		entities.MessageStatusDeleted,
		entities.MessageStatusReceived,
	}

	for _, status := range statuses {
		t.Run(string(status), func(t *testing.T) {
			message := &entities.Message{
				Status:           status,
				SendAttemptCount: 0,
				MaxSendAttempts:  3,
			}

			assert.True(t, shouldCancelNotification(message))
		})
	}
}

func TestShouldCancelNotification_OutstandingStatuses_AreNotCancelled(t *testing.T) {
	statuses := []entities.MessageStatus{
		entities.MessageStatusPending,
		entities.MessageStatusScheduled,
		entities.MessageStatusSending,
	}

	for _, status := range statuses {
		t.Run(string(status), func(t *testing.T) {
			message := &entities.Message{
				Status:           status,
				SendAttemptCount: 0,
				MaxSendAttempts:  3,
			}

			assert.False(t, shouldCancelNotification(message))
		})
	}
}

func TestNotificationWorkerSettings_Defaults(t *testing.T) {
	t.Setenv("PHONE_NOTIFICATION_BATCH_SIZE", "")
	t.Setenv("BULK_CSV_PHONE_INFLIGHT", "")

	batchSize, bulkInFlight := notificationWorkerSettings()

	assert.Equal(t, 20, batchSize)
	assert.Equal(t, 20, bulkInFlight)
}

func TestNotificationWorkerSettings_CustomValues(t *testing.T) {
	t.Setenv("PHONE_NOTIFICATION_BATCH_SIZE", "7")
	t.Setenv("BULK_CSV_PHONE_INFLIGHT", "35")

	batchSize, bulkInFlight := notificationWorkerSettings()

	assert.Equal(t, 7, batchSize)
	assert.Equal(t, 35, bulkInFlight)
}

// Zero means "no per-phone cap" for the in-flight window, but a zero batch
// size would stall the worker, so the batch falls back to its default.
func TestNotificationWorkerSettings_ZeroValues(t *testing.T) {
	t.Setenv("PHONE_NOTIFICATION_BATCH_SIZE", "0")
	t.Setenv("BULK_CSV_PHONE_INFLIGHT", "0")

	batchSize, bulkInFlight := notificationWorkerSettings()

	assert.Equal(t, 20, batchSize)
	assert.Equal(t, 0, bulkInFlight)
}

func TestNotificationWorkerSettings_ClampsToMaximums(t *testing.T) {
	t.Setenv("PHONE_NOTIFICATION_BATCH_SIZE", "999")
	t.Setenv("BULK_CSV_PHONE_INFLIGHT", "999")

	batchSize, bulkInFlight := notificationWorkerSettings()

	assert.Equal(t, notificationWorkerMaxBatchSize, batchSize)
	assert.Equal(t, notificationWorkerMaxInFlight, bulkInFlight)
}

func TestNotificationWorkerSettings_IgnoresInvalidValues(t *testing.T) {
	t.Setenv("PHONE_NOTIFICATION_BATCH_SIZE", "not-a-number")
	t.Setenv("BULK_CSV_PHONE_INFLIGHT", "-5")

	batchSize, bulkInFlight := notificationWorkerSettings()

	assert.Equal(t, 20, batchSize)
	assert.Equal(t, 20, bulkInFlight)
}
