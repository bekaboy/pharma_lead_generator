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
