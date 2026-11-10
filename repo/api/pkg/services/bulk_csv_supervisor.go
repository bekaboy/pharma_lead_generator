package services

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/palantir/stacktrace"
)

const (
	bulkCSVSupervisorInterval    = 30 * time.Second
	bulkCSVSupervisorStallAfter  = 5 * time.Minute
	bulkCSVSupervisorFailures    = 5
	bulkCSVSupervisorBatchSize   = 50
	bulkCSVSupervisorNotifyBatch = 50
)

// BulkCSVSupervisor pauses bulk sends whose phone stopped making progress or
// that have failed repeatedly, then makes sure the admin was told about it.
type BulkCSVSupervisor struct {
	logger        telemetry.Logger
	tracer        telemetry.Tracer
	repository    repositories.BulkCSVRepository
	service       *BulkCSVService
	interval      time.Duration
	stallAfter    time.Duration
	failureStreak int
	batchSize     int
	enabled       bool
}

// NewBulkCSVSupervisor creates a supervisor using the BULK_CSV_* environment
// variables, all of which have safe defaults.
func NewBulkCSVSupervisor(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	repository repositories.BulkCSVRepository,
	service *BulkCSVService,
) *BulkCSVSupervisor {
	enabled := true
	if raw := strings.TrimSpace(os.Getenv("BULK_CSV_SUPERVISOR_ENABLED")); raw != "" {
		enabled = !strings.EqualFold(raw, "false") && raw != "0"
	}

	return &BulkCSVSupervisor{
		logger:        logger.WithService(fmt.Sprintf("%T", &BulkCSVSupervisor{})),
		tracer:        tracer,
		repository:    repository,
		service:       service,
		interval:      durationFromEnv("BULK_CSV_SUPERVISOR_INTERVAL", bulkCSVSupervisorInterval),
		stallAfter:    durationFromEnv("BULK_CSV_STALL_AFTER", bulkCSVSupervisorStallAfter),
		failureStreak: intFromEnv("BULK_CSV_FAILURE_STREAK", bulkCSVSupervisorFailures),
		batchSize:     bulkCSVSupervisorBatchSize,
		enabled:       enabled,
	}
}

// Run checks for stalled sends until the context is cancelled.
func (supervisor *BulkCSVSupervisor) Run(ctx context.Context) {
	ctx, span, ctxLogger := supervisor.tracer.StartWithLogger(ctx, supervisor.logger)
	defer span.End()

	if !supervisor.enabled {
		ctxLogger.Info("bulk CSV supervisor is disabled")
		return
	}

	ctxLogger.Info(fmt.Sprintf(
		"starting bulk CSV supervisor with interval [%s], stall after [%s], failure streak [%d]",
		supervisor.interval, supervisor.stallAfter, supervisor.failureStreak,
	))
	if err := supervisor.ProcessDue(ctx); err != nil {
		ctxLogger.Error(err)
	}

	ticker := time.NewTicker(supervisor.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			ctxLogger.Info("stopping bulk CSV supervisor")
			return
		case <-ticker.C:
			if err := supervisor.ProcessDue(ctx); err != nil {
				ctxLogger.Error(err)
			}
		}
	}
}

// ProcessDue pauses every send that has gone quiet or failed repeatedly.
func (supervisor *BulkCSVSupervisor) ProcessDue(ctx context.Context) error {
	ctx, span, ctxLogger := supervisor.tracer.StartWithLogger(ctx, supervisor.logger)
	defer span.End()

	now := time.Now().UTC()
	sends, err := supervisor.repository.StalledSends(
		ctx,
		now.Add(-supervisor.stallAfter),
		supervisor.failureStreak,
		now,
		supervisor.batchSize,
	)
	if err != nil {
		return supervisor.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load stalled bulk CSV sends"))
	}

	for index := range sends {
		send := sends[index]
		reason := "stalled"
		if send.ConsecutiveFailures >= supervisor.failureStreak {
			reason = "failures"
		}

		result, pauseErr := supervisor.service.Pause(ctx, send.UserID, send.ID, reason)
		if pauseErr != nil {
			ctxLogger.Error(stacktrace.Propagate(
				pauseErr,
				"cannot pause stalled send [%s] for file [%s]",
				send.ID, send.FileID,
			))
			continue
		}
		ctxLogger.Info(fmt.Sprintf(
			"paused bulk CSV send [%s] for file [%s] with reason [%s] and [%d] recipients remaining",
			send.ID, send.FileID, reason, result.Remaining,
		))
	}

	// Retry pause notifications that failed earlier. Pause is idempotent and
	// claims the notification row, so this can never double-notify.
	unnotified, err := supervisor.repository.UnnotifiedPausedSends(ctx, bulkCSVSupervisorNotifyBatch)
	if err != nil {
		return supervisor.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load unnotified paused bulk CSV sends"))
	}
	for index := range unnotified {
		send := unnotified[index]
		if _, pauseErr := supervisor.service.Pause(ctx, send.UserID, send.ID, send.PauseReason); pauseErr != nil {
			ctxLogger.Error(stacktrace.Propagate(pauseErr, "cannot retry pause notification for send [%s]", send.ID))
		}
	}

	return nil
}

func durationFromEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func intFromEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
