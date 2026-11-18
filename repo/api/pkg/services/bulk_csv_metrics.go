package services

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelMetric "go.opentelemetry.io/otel/metric"
)

// BulkCSVMetrics records the reliability signals for bulk sends and the
// notification worker. Instruments are created from the global OTel meter
// provider so self-hosted instances without an exporter simply get no-ops.
type BulkCSVMetrics struct {
	sendCreated              otelMetric.Int64Counter
	recipientsQueued         otelMetric.Int64Counter
	recipientsSuppressed     otelMetric.Int64Counter
	recipientStatus          otelMetric.Int64Counter
	workerClaimed            otelMetric.Int64Counter
	workerRecovered          otelMetric.Int64Counter
	workerSubmissions        otelMetric.Int64Counter
	workerSubmissionDuration otelMetric.Float64Histogram
	notificationOutcomes     otelMetric.Int64Counter
	pauses                   otelMetric.Int64Counter
	resumes                  otelMetric.Int64Counter
	cancels                  otelMetric.Int64Counter
}

// NewBulkCSVMetrics creates the bulk send instrument set.
func NewBulkCSVMetrics(projectID string) *BulkCSVMetrics {
	meter := otel.GetMeterProvider().Meter(projectID)

	sendCreated, _ := meter.Int64Counter(
		"httpsms.bulk.send.created",
		otelMetric.WithUnit("{send}"),
		otelMetric.WithDescription("Number of bulk sends queued"),
	)
	recipientsQueued, _ := meter.Int64Counter(
		"httpsms.bulk.recipients.queued",
		otelMetric.WithUnit("{recipient}"),
		otelMetric.WithDescription("Number of bulk send recipients queued"),
	)
	recipientsSuppressed, _ := meter.Int64Counter(
		"httpsms.bulk.recipients.suppressed",
		otelMetric.WithUnit("{recipient}"),
		otelMetric.WithDescription("Number of bulk send recipients skipped because they opted out"),
	)
	recipientStatus, _ := meter.Int64Counter(
		"httpsms.bulk.recipient.status",
		otelMetric.WithUnit("{recipient}"),
		otelMetric.WithDescription("Number of bulk recipient status transitions"),
	)
	workerClaimed, _ := meter.Int64Counter(
		"httpsms.bulk.worker.claimed",
		otelMetric.WithUnit("{recipient}"),
		otelMetric.WithDescription("Number of bulk recipients claimed by a worker pass"),
	)
	workerRecovered, _ := meter.Int64Counter(
		"httpsms.bulk.worker.recovered",
		otelMetric.WithUnit("{recipient}"),
		otelMetric.WithDescription("Number of stale bulk recipients recovered after a worker crash"),
	)
	workerSubmissions, _ := meter.Int64Counter(
		"httpsms.bulk.worker.submissions",
		otelMetric.WithUnit("{recipient}"),
		otelMetric.WithDescription("Number of bulk recipient submission attempts by outcome"),
	)
	workerSubmissionDuration, _ := meter.Float64Histogram(
		"httpsms.bulk.worker.submission.duration",
		otelMetric.WithUnit("ms"),
		otelMetric.WithDescription("Duration of bulk recipient submission attempts"),
	)
	notificationOutcomes, _ := meter.Int64Counter(
		"httpsms.notification.worker.outcomes",
		otelMetric.WithUnit("{notification}"),
		otelMetric.WithDescription("Number of notification worker outcomes"),
	)
	pauses, _ := meter.Int64Counter(
		"httpsms.bulk.send.paused",
		otelMetric.WithUnit("{send}"),
		otelMetric.WithDescription("Number of bulk sends paused by reason"),
	)
	resumes, _ := meter.Int64Counter(
		"httpsms.bulk.send.resumed",
		otelMetric.WithUnit("{send}"),
		otelMetric.WithDescription("Number of bulk sends resumed"),
	)
	cancels, _ := meter.Int64Counter(
		"httpsms.bulk.send.cancelled",
		otelMetric.WithUnit("{send}"),
		otelMetric.WithDescription("Number of bulk sends cancelled by the admin"),
	)

	return &BulkCSVMetrics{
		sendCreated:              sendCreated,
		recipientsQueued:         recipientsQueued,
		recipientsSuppressed:     recipientsSuppressed,
		recipientStatus:          recipientStatus,
		workerClaimed:            workerClaimed,
		workerRecovered:          workerRecovered,
		workerSubmissions:        workerSubmissions,
		workerSubmissionDuration: workerSubmissionDuration,
		notificationOutcomes:     notificationOutcomes,
		pauses:                   pauses,
		resumes:                  resumes,
		cancels:                  cancels,
	}
}

// RecordSendCreated records a newly queued bulk send.
func (metrics *BulkCSVMetrics) RecordSendCreated(ctx context.Context, queued int, suppressed int) {
	if metrics == nil {
		return
	}
	if metrics.sendCreated != nil {
		metrics.sendCreated.Add(ctx, 1)
	}
	if metrics.recipientsQueued != nil {
		metrics.recipientsQueued.Add(ctx, int64(queued))
	}
	if metrics.recipientsSuppressed != nil {
		metrics.recipientsSuppressed.Add(ctx, int64(suppressed))
	}
}

// RecordRecipientStatus records one bulk recipient status transition.
func (metrics *BulkCSVMetrics) RecordRecipientStatus(ctx context.Context, status string) {
	if metrics == nil || metrics.recipientStatus == nil {
		return
	}
	metrics.recipientStatus.Add(ctx, 1, otelMetric.WithAttributes(attribute.String("status", status)))
}

// RecordWorkerClaimed records how many recipients a worker pass claimed.
func (metrics *BulkCSVMetrics) RecordWorkerClaimed(ctx context.Context, count int) {
	if metrics == nil || metrics.workerClaimed == nil || count <= 0 {
		return
	}
	metrics.workerClaimed.Add(ctx, int64(count))
}

// RecordWorkerRecovered records how many stale recipients a worker pass recovered.
func (metrics *BulkCSVMetrics) RecordWorkerRecovered(ctx context.Context, count int) {
	if metrics == nil || metrics.workerRecovered == nil || count <= 0 {
		return
	}
	metrics.workerRecovered.Add(ctx, int64(count))
}

// RecordSubmission records one recipient submission attempt.
func (metrics *BulkCSVMetrics) RecordSubmission(ctx context.Context, outcome string, duration time.Duration) {
	if metrics == nil {
		return
	}
	attributes := otelMetric.WithAttributes(attribute.String("outcome", outcome))
	if metrics.workerSubmissions != nil {
		metrics.workerSubmissions.Add(ctx, 1, attributes)
	}
	if metrics.workerSubmissionDuration != nil {
		metrics.workerSubmissionDuration.Record(ctx, float64(duration.Milliseconds()), attributes)
	}
}

// RecordNotificationOutcome records notification worker outcomes.
func (metrics *BulkCSVMetrics) RecordNotificationOutcome(ctx context.Context, outcome string, count int) {
	if metrics == nil || metrics.notificationOutcomes == nil || count <= 0 {
		return
	}
	metrics.notificationOutcomes.Add(ctx, int64(count), otelMetric.WithAttributes(attribute.String("outcome", outcome)))
}

// RecordSendPaused records a paused bulk send.
func (metrics *BulkCSVMetrics) RecordSendPaused(ctx context.Context, reason string) {
	if metrics == nil || metrics.pauses == nil {
		return
	}
	metrics.pauses.Add(ctx, 1, otelMetric.WithAttributes(attribute.String("reason", reason)))
}

// RecordSendResumed records a resumed bulk send.
func (metrics *BulkCSVMetrics) RecordSendResumed(ctx context.Context) {
	if metrics == nil || metrics.resumes == nil {
		return
	}
	metrics.resumes.Add(ctx, 1)
}

// RecordSendCancelled records a bulk send abandoned by the admin.
func (metrics *BulkCSVMetrics) RecordSendCancelled(ctx context.Context) {
	if metrics == nil || metrics.cancels == nil {
		return
	}
	metrics.cancels.Add(ctx, 1)
}
