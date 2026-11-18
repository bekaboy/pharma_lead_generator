package services

import (
	"context"
	"fmt"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/google/uuid"
	"github.com/nyaruka/phonenumbers"
	"github.com/palantir/stacktrace"
)

const (
	bulkCSVWorkerBatchSize   = 50
	bulkCSVWorkerInterval    = 2 * time.Second
	bulkCSVWorkerStaleAfter  = 2 * time.Minute
	bulkCSVWorkerMaxAttempts = 5
)

// BulkCSVWorker submits queued bulk CSV recipients to the message pipeline.
type BulkCSVWorker struct {
	logger         telemetry.Logger
	tracer         telemetry.Tracer
	repository     repositories.BulkCSVRepository
	messageService *MessageService
	metrics        *BulkCSVMetrics
	batchSize      int
	interval       time.Duration
	staleAfter     time.Duration
	maxAttempts    uint
	workerID       string
}

// NewBulkCSVWorker creates a new BulkCSVWorker.
func NewBulkCSVWorker(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	repository repositories.BulkCSVRepository,
	messageService *MessageService,
	metrics *BulkCSVMetrics,
) *BulkCSVWorker {
	return &BulkCSVWorker{
		logger:         logger.WithService(fmt.Sprintf("%T", &BulkCSVWorker{})),
		tracer:         tracer,
		repository:     repository,
		messageService: messageService,
		metrics:        metrics,
		batchSize:      bulkCSVWorkerBatchSize,
		interval:       bulkCSVWorkerInterval,
		staleAfter:     bulkCSVWorkerStaleAfter,
		maxAttempts:    bulkCSVWorkerMaxAttempts,
		workerID:       uuid.NewString(),
	}
}

// Run processes queued recipients until the context is cancelled.
func (worker *BulkCSVWorker) Run(ctx context.Context) {
	ctx, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	ctxLogger.Info(fmt.Sprintf("starting bulk CSV worker [%s] with interval [%s]", worker.workerID, worker.interval))
	if err := worker.ProcessDue(ctx); err != nil {
		ctxLogger.Error(err)
	}

	ticker := time.NewTicker(worker.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			ctxLogger.Info(fmt.Sprintf("stopping bulk CSV worker [%s]", worker.workerID))
			return
		case <-ticker.C:
			if err := worker.ProcessDue(ctx); err != nil {
				ctxLogger.Error(err)
			}
		}
	}
}

// ProcessDue runs one worker pass.
func (worker *BulkCSVWorker) ProcessDue(ctx context.Context) error {
	ctx, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	now := time.Now().UTC()
	sendIDs := make(map[uuid.UUID]struct{})

	recoveredSendIDs, err := worker.repository.RecoverStaleRecipients(ctx, now.Add(-worker.staleAfter), worker.maxAttempts, now)
	if err != nil {
		ctxLogger.Error(err)
	}
	worker.metrics.RecordWorkerRecovered(ctx, len(recoveredSendIDs))
	for _, sendID := range recoveredSendIDs {
		sendIDs[sendID] = struct{}{}
	}

	recipients, err := worker.repository.ClaimRecipients(ctx, now, worker.batchSize, worker.workerID)
	if err != nil {
		return err
	}
	worker.metrics.RecordWorkerClaimed(ctx, len(recipients))

	for i := range recipients {
		worker.processRecipient(ctx, &recipients[i])
		sendIDs[recipients[i].SendID] = struct{}{}
	}

	for sendID := range sendIDs {
		worker.finalizeSend(ctx, sendID, time.Now().UTC())
	}
	return nil
}

func (worker *BulkCSVWorker) processRecipient(ctx context.Context, recipient *entities.BulkCSVSendRecipient) {
	ctx, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	started := time.Now()
	outcome := "failed"
	defer func() {
		worker.metrics.RecordSubmission(ctx, outcome, time.Since(started))
	}()

	if recipient.Attempts > worker.maxAttempts {
		worker.markFailed(ctx, recipient, "maximum submission attempts exceeded")
		return
	}

	owner, err := phonenumbers.Parse(recipient.Sender, phonenumbers.UNKNOWN_REGION)
	if err != nil {
		worker.markFailed(ctx, recipient, fmt.Sprintf("invalid sender [%s]", recipient.Sender))
		return
	}

	requestID := bulkCSVRecipientRequestID(recipient)
	message, err := worker.messageService.SendMessageIdempotent(ctx, MessageSendParams{
		Source:            "bulk-csv-worker",
		Owner:             owner,
		Contact:           recipient.PhoneNumber,
		Content:           recipient.Content,
		Attachments:       []string(recipient.AttachmentURLs),
		SendAt:            recipient.SendAt,
		RequestID:         &requestID,
		UserID:            recipient.UserID,
		RequestReceivedAt: time.Now().UTC(),
		MessageID:         bulkCSVRecipientMessageID(recipient),
	})
	if err != nil {
		outcome = worker.retryOrFail(ctx, recipient, err)
		return
	}

	marked, err := worker.repository.MarkRecipientScheduled(ctx, recipient.ID, worker.workerID, message.ID, time.Now().UTC())
	if err != nil {
		ctxLogger.Error(err)
		return
	}
	if !marked {
		// The recipient was cancelled while this worker was submitting it.
		outcome = "cancelled"
		if err := worker.messageService.CancelMessage(ctx, recipient.UserID, message.ID, "bulk-csv-worker"); err != nil {
			ctxLogger.Error(err)
		}
		return
	}

	outcome = "scheduled"
}

func (worker *BulkCSVWorker) retryOrFail(ctx context.Context, recipient *entities.BulkCSVSendRecipient, err error) string {
	_, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	if recipient.Attempts >= worker.maxAttempts || stacktrace.GetCode(err) == repositories.ErrCodeNotFound {
		worker.markFailed(ctx, recipient, err.Error())
		return "failed"
	}

	scheduledAt := time.Now().UTC().Add(bulkCSVRetryBackoff(recipient.Attempts))
	marked, markErr := worker.repository.MarkRecipientRetry(ctx, recipient.ID, worker.workerID, scheduledAt, err.Error(), time.Now().UTC())
	if markErr != nil {
		ctxLogger.Error(markErr)
		return "failed"
	}
	if !marked {
		ctxLogger.Info(fmt.Sprintf("recipient [%s] was cancelled before retry", recipient.ID))
		return "cancelled"
	}
	return "retry"
}

func (worker *BulkCSVWorker) markFailed(ctx context.Context, recipient *entities.BulkCSVSendRecipient, reason string) {
	_, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	if _, err := worker.repository.MarkRecipientFailed(ctx, recipient.ID, worker.workerID, reason, time.Now().UTC()); err != nil {
		ctxLogger.Error(err)
	}
	if err := worker.repository.MarkSendFailure(ctx, recipient.SendID, time.Now().UTC()); err != nil {
		ctxLogger.Error(err)
	}
}

func (worker *BulkCSVWorker) finalizeSend(ctx context.Context, sendID uuid.UUID, timestamp time.Time) {
	_, span, ctxLogger := worker.tracer.StartWithLogger(ctx, worker.logger)
	defer span.End()

	send, err := worker.repository.RefreshSendCounts(ctx, sendID, timestamp)
	if err != nil {
		ctxLogger.Error(err)
		return
	}

	if send.Status == entities.BulkCSVSendStatusCancelled {
		// The admin abandoned the batch. Leave the file ready for a new send.
		if err = worker.repository.UpdateFileMeta(ctx, send.UserID, send.FileID, entities.BulkCSVStatusReady, nil); err != nil {
			ctxLogger.Error(err)
		}
		return
	}

	if send.Status == entities.BulkCSVSendStatusPaused {
		if err = worker.repository.UpdateFileMeta(ctx, send.UserID, send.FileID, entities.BulkCSVStatusPaused, nil); err != nil {
			ctxLogger.Error(err)
		}
		return
	}

	status := entities.BulkCSVStatusSending
	if send.CompletedAt != nil {
		status = entities.BulkCSVStatusReady
		if send.Scheduled > 0 {
			status = entities.BulkCSVStatusSent
		}
	}
	if err = worker.repository.UpdateFileMeta(ctx, send.UserID, send.FileID, status, send.CompletedAt); err != nil {
		ctxLogger.Error(err)
	}
}

func bulkCSVRetryBackoff(attempts uint) time.Duration {
	backoff := time.Duration(attempts) * 10 * time.Second
	if backoff > 2*time.Minute {
		return 2 * time.Minute
	}
	return backoff
}

func bulkCSVRecipientRequestID(recipient *entities.BulkCSVSendRecipient) string {
	return fmt.Sprintf("%s:%d:%d", recipient.SendID, recipient.Position, recipient.Generation)
}

func bulkCSVRecipientMessageID(recipient *entities.BulkCSVSendRecipient) uuid.UUID {
	return uuid.NewSHA1(recipient.SendID, []byte(fmt.Sprintf("%d:%d", recipient.Position, recipient.Generation)))
}
