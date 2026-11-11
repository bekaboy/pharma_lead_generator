package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"
)

const (
	notificationWorkerBatchSize    = 20
	notificationWorkerMaxBatchSize = 50
	// notificationWorkerBulkInFlight is the number of bulk messages a phone may
	// have pushed but not yet sent. Slots are released as each message finishes.
	notificationWorkerBulkInFlight = 20
	notificationWorkerMaxInFlight  = 500

	notificationWorkerInterval    = 5 * time.Second
	notificationWorkerStaleAfter  = 2 * time.Minute
	notificationWorkerMaxAttempts = 5
	notificationWorkerRecoveryAge = 2 * time.Minute
)

// NotificationWorker sends due phone notifications and recovers outstanding messages.
type NotificationWorker struct {
	logger                 telemetry.Logger
	tracer                 telemetry.Tracer
	notificationService    *PhoneNotificationService
	notificationRepository repositories.PhoneNotificationRepository
	messageRepository      repositories.MessageRepository
	messageService         *MessageService
	metrics                *BulkCSVMetrics
	batchSize              int
	bulkInFlight           int
	interval               time.Duration
	staleAfter             time.Duration
	workerID               string
}

// NewNotificationWorker creates a new NotificationWorker.
func NewNotificationWorker(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	notificationService *PhoneNotificationService,
	notificationRepository repositories.PhoneNotificationRepository,
	messageRepository repositories.MessageRepository,
	messageService *MessageService,
	metrics *BulkCSVMetrics,
) *NotificationWorker {
	batchSize, bulkInFlight := notificationWorkerSettings()

	return &NotificationWorker{
		logger:                 logger.WithService(fmt.Sprintf("%T", &NotificationWorker{})),
		tracer:                 tracer,
		notificationService:    notificationService,
		notificationRepository: notificationRepository,
		messageRepository:      messageRepository,
		messageService:         messageService,
		metrics:                metrics,
		batchSize:              batchSize,
		bulkInFlight:           bulkInFlight,
		interval:               notificationWorkerInterval,
		staleAfter:             notificationWorkerStaleAfter,
		workerID:               uuid.NewString(),
	}
}

// notificationWorkerSettings reads the tunables from the environment. The
// bulk in-flight window accepts 0, which disables the per-phone cap.
func notificationWorkerSettings() (batchSize int, bulkInFlight int) {
	batchSize = nonNegativeIntFromEnv("PHONE_NOTIFICATION_BATCH_SIZE", notificationWorkerBatchSize)
	if batchSize < 1 {
		batchSize = notificationWorkerBatchSize
	}
	if batchSize > notificationWorkerMaxBatchSize {
		batchSize = notificationWorkerMaxBatchSize
	}

	bulkInFlight = nonNegativeIntFromEnv("BULK_CSV_PHONE_INFLIGHT", notificationWorkerBulkInFlight)
	if bulkInFlight > notificationWorkerMaxInFlight {
		bulkInFlight = notificationWorkerMaxInFlight
	}

	return batchSize, bulkInFlight
}

// nonNegativeIntFromEnv parses an integer environment variable. Unlike
// intFromEnv it accepts zero, because zero has a meaning for some settings.
func nonNegativeIntFromEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return fallback
	}
	return value
}

// Run processes due notifications until the context is cancelled.
func (worker *NotificationWorker) Run(ctx context.Context) {
	ctx, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	ctxLogger.Info(fmt.Sprintf(
		"starting notification worker [%s] with interval [%s], batch size [%d] and bulk in-flight window [%d]",
		worker.workerID, worker.interval, worker.batchSize, worker.bulkInFlight,
	))
	if err := worker.ProcessDue(ctx); err != nil {
		ctxLogger.Error(err)
	}

	ticker := time.NewTicker(worker.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			ctxLogger.Info(fmt.Sprintf("stopping notification worker [%s]", worker.workerID))
			return
		case <-ticker.C:
			if err := worker.ProcessDue(ctx); err != nil {
				ctxLogger.Error(err)
			}
		}
	}
}

// ProcessDue runs one worker pass.
func (worker *NotificationWorker) ProcessDue(ctx context.Context) error {
	ctx, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	if recovered, err := worker.notificationRepository.RecoverStale(ctx, time.Now().UTC().Add(-worker.staleAfter)); err != nil {
		ctxLogger.Error(err)
	} else if recovered > 0 {
		ctxLogger.Info(fmt.Sprintf("recovered [%d] stale notifications", recovered))
		worker.metrics.RecordNotificationOutcome(ctx, "stale_recovered", int(recovered))
	}

	notifications, err := worker.notificationRepository.ClaimDue(ctx, time.Now().UTC(), worker.batchSize, worker.bulkInFlight, worker.workerID)
	if err != nil {
		return err
	}

	for i := range notifications {
		worker.processNotification(ctx, &notifications[i])
	}

	if err = worker.processExpiredMessages(ctx); err != nil {
		ctxLogger.Error(err)
	}

	if err = worker.recoverMissingNotifications(ctx); err != nil {
		ctxLogger.Error(err)
	}

	if pending, err := worker.notificationRepository.CountPending(ctx); err != nil {
		ctxLogger.Error(err)
	} else if pending > 0 {
		ctxLogger.Info(fmt.Sprintf("notification backlog is [%d]", pending))
	}

	return nil
}

func (worker *NotificationWorker) processNotification(ctx context.Context, notification *entities.PhoneNotification) {
	ctx, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	if notification.Attempts > notificationWorkerMaxAttempts {
		if err := worker.notificationRepository.MarkFailed(ctx, notification.ID, "maximum notification attempts exceeded"); err != nil {
			ctxLogger.Error(err)
		}
		worker.metrics.RecordNotificationOutcome(ctx, "failed", 1)
		return
	}

	message, err := worker.messageRepository.Load(ctx, notification.UserID, notification.MessageID)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeNotFound {
			worker.markCancelled(ctx, notification, "message not found")
			return
		}
		worker.retryOrFail(ctx, notification, err)
		return
	}

	if shouldCancelNotification(message) {
		worker.markCancelled(ctx, notification, fmt.Sprintf("message status is %s", message.Status))
		return
	}

	if message.IsSending() {
		worker.markCancelled(ctx, notification, "message is already being sent")
		return
	}

	err = worker.notificationService.SendClaimed(ctx, &PhoneNotificationSendParams{
		UserID:              notification.UserID,
		PhoneID:             notification.PhoneID,
		PhoneNotificationID: notification.ID,
		Source:              "notification-worker",
		ScheduledAt:         notification.ScheduledAt,
		MessageID:           notification.MessageID,
	})
	if err == nil {
		worker.metrics.RecordNotificationOutcome(ctx, "notified", 1)
		return
	}

	var sendError *NotificationSendError
	if errors.As(err, &sendError) && !sendError.Retryable {
		if markErr := worker.notificationRepository.MarkFailed(ctx, notification.ID, err.Error()); markErr != nil {
			ctxLogger.Error(markErr)
		}
		worker.metrics.RecordNotificationOutcome(ctx, "failed", 1)
		return
	}

	worker.retryOrFail(ctx, notification, err)
}

func (worker *NotificationWorker) retryOrFail(ctx context.Context, notification *entities.PhoneNotification, err error) {
	_, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	if notification.Attempts >= notificationWorkerMaxAttempts {
		if markErr := worker.notificationRepository.MarkFailed(ctx, notification.ID, err.Error()); markErr != nil {
			ctxLogger.Error(markErr)
		}
		worker.metrics.RecordNotificationOutcome(ctx, "failed", 1)
		return
	}

	scheduledAt := time.Now().UTC().Add(notificationRetryBackoff(notification.Attempts))
	if markErr := worker.notificationRepository.MarkRetry(ctx, notification.ID, scheduledAt, err.Error()); markErr != nil {
		ctxLogger.Error(markErr)
		worker.metrics.RecordNotificationOutcome(ctx, "failed", 1)
		return
	}
	worker.metrics.RecordNotificationOutcome(ctx, "retry", 1)
}

func (worker *NotificationWorker) markCancelled(ctx context.Context, notification *entities.PhoneNotification, reason string) {
	_, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	if err := worker.notificationRepository.MarkCancelled(ctx, notification.ID, reason); err != nil {
		ctxLogger.Error(err)
		return
	}
	worker.metrics.RecordNotificationOutcome(ctx, "cancelled", 1)
}

func (worker *NotificationWorker) processExpiredMessages(ctx context.Context) error {
	messages, err := worker.messageRepository.IndexExpirationCandidates(ctx, time.Now().UTC(), worker.batchSize)
	if err != nil {
		return err
	}

	for _, message := range messages {
		if err := worker.messageService.CheckExpired(ctx, MessageCheckExpired{
			MessageID: message.ID,
			UserID:    message.UserID,
			Source:    "notification-worker",
		}); err != nil {
			worker.logger.Error(err)
			continue
		}
		worker.metrics.RecordNotificationOutcome(ctx, "expired", 1)
	}

	return nil
}

func (worker *NotificationWorker) recoverMissingNotifications(ctx context.Context) error {
	messages, err := worker.messageRepository.IndexPendingWithoutNotification(
		ctx,
		time.Now().UTC().Add(-notificationWorkerRecoveryAge),
		worker.batchSize,
	)
	if err != nil {
		return err
	}

	for _, message := range messages {
		if err := worker.messageService.RequeueMessage(ctx, message, "notification-worker"); err != nil {
			worker.logger.Error(err)
			continue
		}
		worker.metrics.RecordNotificationOutcome(ctx, "requeued", 1)
	}

	return nil
}

func notificationRetryBackoff(attempts uint) time.Duration {
	if attempts > 5 {
		attempts = 5
	}
	return time.Duration(1<<attempts) * 5 * time.Second
}

// shouldCancelNotification reports whether a notification can no longer be sent.
// Expired messages are retried while send attempts remain, because expiring a
// message schedules a retry notification without changing its status back to
// scheduled when the notification-scheduled event cannot be dispatched.
func shouldCancelNotification(message *entities.Message) bool {
	if message.Status == entities.MessageStatusExpired && message.CanBeRescheduled() {
		return false
	}

	return isTerminalMessageStatus(message.Status)
}

func isTerminalMessageStatus(status entities.MessageStatus) bool {
	switch status {
	case entities.MessageStatusSent,
		entities.MessageStatusDelivered,
		entities.MessageStatusFailed,
		entities.MessageStatusExpired,
		entities.MessageStatusCancelled,
		entities.MessageStatusDeleted,
		entities.MessageStatusReceived:
		return true
	default:
		return false
	}
}
