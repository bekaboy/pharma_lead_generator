package repositories

import (
	"context"
	"fmt"
	"time"

	"github.com/cockroachdb/cockroach-go/v2/crdb/crdbgorm"
	"github.com/google/uuid"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/palantir/stacktrace"
	"gorm.io/gorm"
)

// gormPhoneNotificationRepository persists entities.PhoneNotification records.
type gormPhoneNotificationRepository struct {
	logger telemetry.Logger
	tracer telemetry.Tracer
	db     *gorm.DB
}

// NewGormPhoneNotificationRepository creates a GORM-backed PhoneNotificationRepository.
func NewGormPhoneNotificationRepository(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	db *gorm.DB,
) PhoneNotificationRepository {
	return &gormPhoneNotificationRepository{
		logger: logger.WithService(fmt.Sprintf("%T", &gormPhoneNotificationRepository{})),
		tracer: tracer,
		db:     db,
	}
}

// DeleteAllForUser deletes all phone notifications that belong to a user.
func (repository *gormPhoneNotificationRepository) DeleteAllForUser(
	ctx context.Context,
	userID entities.UserID,
) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if err := repository.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Delete(&entities.PhoneNotification{}).Error; err != nil {
		return repository.tracer.WrapErrorSpan(
			span,
			stacktrace.Propagate(
				err,
				"cannot delete all [%T] for user with ID [%s]",
				&entities.PhoneNotification{},
				userID,
			),
		)
	}

	return nil
}

// DeleteByMessageID deletes all entities.PhoneNotification for a user and message ID.
func (repository *gormPhoneNotificationRepository) DeleteByMessageID(ctx context.Context, userID entities.UserID, messageID uuid.UUID) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	err := repository.db.WithContext(ctx).
		Where("user_id = ? AND message_id = ?", userID, messageID).
		Delete(&entities.PhoneNotification{}).Error
	if err != nil {
		msg := fmt.Sprintf("cannot delete [%T] for user [%s] and message with ID [%s]", &entities.PhoneNotification{}, userID, messageID)
		return repository.tracer.WrapErrorSpan(span,
			stacktrace.Propagate(err, msg),
		)
	}

	return nil
}

// CancelByMessageID cancels pending notifications for a message.
func (repository *gormPhoneNotificationRepository) CancelByMessageID(ctx context.Context, userID entities.UserID, messageID uuid.UUID, reason string) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("user_id = ? AND message_id = ?", userID, messageID).
		Where("status IN ?", []string{
			entities.PhoneNotificationStatusPending,
			entities.PhoneNotificationStatusProcessing,
		}).
		Updates(map[string]interface{}{
			"status":     entities.PhoneNotificationStatusCancelled,
			"last_error": reason,
			"locked_at":  nil,
			"locked_by":  "",
		}).Error
	if err != nil {
		msg := fmt.Sprintf("cannot cancel [%T] for user [%s] and message with ID [%s]", &entities.PhoneNotification{}, userID, messageID)
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return nil
}

// UpdateStatus updates the status of a phone notification.
func (repository *gormPhoneNotificationRepository) UpdateStatus(ctx context.Context, notificationID uuid.UUID, status entities.PhoneNotificationStatus) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	err := repository.db.
		WithContext(ctx).
		Model(&entities.PhoneNotification{ID: notificationID}).
		Update("status", status).
		Error
	if err != nil {
		return repository.tracer.WrapErrorSpan(
			span,
			stacktrace.Propagate(
				err,
				"cannot update notification [%s] with status [%s]",
				notificationID,
				status,
			),
		)
	}

	return nil
}

// ClaimDue atomically claims due pending notifications for processing.
//
// Bulk CSV notifications are held back while a phone already has
// bulkInFlight messages that were pushed to it but have not finished sending.
// A slot is released as soon as the phone reports the message as sent,
// delivered, failed or expired, which gives each phone a sliding window
// instead of one large burst. Messages outside a bulk CSV send are never
// gated. Paused sends are excluded from both the backlog count and the
// candidate set so that a paused file cannot block a new send.
func (repository *gormPhoneNotificationRepository) ClaimDue(
	ctx context.Context,
	now time.Time,
	limit int,
	bulkInFlight int,
	workerID string,
) ([]entities.PhoneNotification, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	notifications := make([]entities.PhoneNotification, 0)
	query := `
		WITH inflight AS (
			SELECT pn.phone_id, COUNT(*) AS inflight
			FROM phone_notifications pn
			JOIN bulk_csv_send_recipients r ON r.message_id = pn.message_id::uuid
			JOIN bulk_csv_sends s ON s.id = r.send_id
			WHERE pn.status IN (?, ?)
			  AND r.status IN (?, ?)
			  AND s.status IN (?, ?)
			GROUP BY pn.phone_id
		),
		due AS (
			SELECT pn.id,
			       pn.phone_id,
			       pn.scheduled_at,
			       pn.created_at,
			       COALESCE(i.inflight, 0) AS inflight,
			       EXISTS (
			           SELECT 1
			           FROM bulk_csv_send_recipients r
			           WHERE r.message_id = pn.message_id::uuid
			       ) AS is_bulk
			FROM phone_notifications pn
			LEFT JOIN inflight i ON i.phone_id = pn.phone_id
			WHERE pn.status = ? AND pn.scheduled_at <= ?
			  AND NOT EXISTS (
				SELECT 1
				FROM bulk_csv_send_recipients r
				JOIN bulk_csv_sends s ON s.id = r.send_id
				WHERE r.message_id = pn.message_id::uuid
				  AND s.status = ?
			  )
		),
		slotted AS (
			SELECT d.*,
			       ROW_NUMBER() OVER (
			           PARTITION BY d.phone_id, d.is_bulk
			           ORDER BY d.scheduled_at ASC, d.created_at ASC
			       ) AS slot
			FROM due d
		),
		locked AS (
			SELECT pn.id
			FROM phone_notifications pn
			JOIN slotted s ON s.id = pn.id
			WHERE NOT s.is_bulk
			   OR ? = 0
			   OR s.slot <= GREATEST(? - s.inflight, 0)
			ORDER BY s.scheduled_at ASC, s.created_at ASC
			LIMIT ?
			FOR UPDATE OF pn SKIP LOCKED
		)
		UPDATE phone_notifications AS n
		SET status = ?,
			locked_at = ?,
			locked_by = ?,
			attempts = n.attempts + 1,
			updated_at = ?
		FROM locked
		WHERE n.id = locked.id
		RETURNING n.*
	`
	if err := repository.db.WithContext(ctx).Raw(
		query,
		entities.PhoneNotificationStatusProcessing,
		entities.PhoneNotificationStatusSent,
		entities.BulkCSVRecipientStatusScheduled,
		entities.BulkCSVRecipientStatusSending,
		entities.BulkCSVSendStatusQueued,
		entities.BulkCSVSendStatusSending,
		entities.PhoneNotificationStatusPending,
		now,
		entities.BulkCSVSendStatusPaused,
		bulkInFlight,
		bulkInFlight,
		limit,
		entities.PhoneNotificationStatusProcessing,
		now,
		workerID,
		now,
	).Scan(&notifications).Error; err != nil {
		msg := fmt.Sprintf("cannot claim due notifications before [%s]", now)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return notifications, nil
}

// MarkSent marks a claimed notification as successfully sent.
func (repository *gormPhoneNotificationRepository) MarkSent(ctx context.Context, notificationID uuid.UUID, sentAt time.Time) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("id = ?", notificationID).
		Updates(map[string]interface{}{
			"status":     entities.PhoneNotificationStatusSent,
			"sent_at":    sentAt,
			"locked_at":  nil,
			"locked_by":  "",
			"updated_at": sentAt,
		}).Error
	if err != nil {
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot mark notification [%s] as sent", notificationID))
	}

	return nil
}

// MarkRetry releases a claimed notification and schedules a retry.
func (repository *gormPhoneNotificationRepository) MarkRetry(
	ctx context.Context,
	notificationID uuid.UUID,
	scheduledAt time.Time,
	lastError string,
) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	now := time.Now().UTC()
	err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("id = ?", notificationID).
		Updates(map[string]interface{}{
			"status":       entities.PhoneNotificationStatusPending,
			"scheduled_at": scheduledAt,
			"last_error":   lastError,
			"locked_at":    nil,
			"locked_by":    "",
			"updated_at":   now,
		}).Error
	if err != nil {
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot reschedule notification [%s]", notificationID))
	}

	return nil
}

// MarkFailed marks a claimed notification as permanently failed.
func (repository *gormPhoneNotificationRepository) MarkFailed(ctx context.Context, notificationID uuid.UUID, lastError string) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	now := time.Now().UTC()
	err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("id = ?", notificationID).
		Updates(map[string]interface{}{
			"status":     entities.PhoneNotificationStatusFailed,
			"last_error": lastError,
			"locked_at":  nil,
			"locked_by":  "",
			"updated_at": now,
		}).Error
	if err != nil {
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot mark notification [%s] as failed", notificationID))
	}

	return nil
}

// MarkCancelled marks a claimed notification as no longer needed.
func (repository *gormPhoneNotificationRepository) MarkCancelled(ctx context.Context, notificationID uuid.UUID, reason string) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	now := time.Now().UTC()
	err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("id = ?", notificationID).
		Updates(map[string]interface{}{
			"status":     entities.PhoneNotificationStatusCancelled,
			"last_error": reason,
			"locked_at":  nil,
			"locked_by":  "",
			"updated_at": now,
		}).Error
	if err != nil {
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot cancel notification [%s]", notificationID))
	}

	return nil
}

// RecoverStale releases processing notifications whose worker lock is stale.
func (repository *gormPhoneNotificationRepository) RecoverStale(ctx context.Context, staleBefore time.Time) (int64, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	result := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("status = ?", entities.PhoneNotificationStatusProcessing).
		Where("locked_at < ?", staleBefore).
		Updates(map[string]interface{}{
			"status":     entities.PhoneNotificationStatusPending,
			"locked_at":  nil,
			"locked_by":  "",
			"updated_at": time.Now().UTC(),
		})
	if result.Error != nil {
		return 0, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot recover stale notifications before [%s]", staleBefore))
	}

	return result.RowsAffected, nil
}

// CountPending returns the number of notifications waiting to be sent.
func (repository *gormPhoneNotificationRepository) CountPending(ctx context.Context) (int64, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	var count int64
	err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("status = ?", entities.PhoneNotificationStatusPending).
		Count(&count).Error
	if err != nil {
		return 0, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot count pending notifications"))
	}

	return count, nil
}

// Schedule stores a phone notification and calculates its final scheduled time.
// The final time is determined by combining:
// 1. the next allowed time from the message send schedule
// 2. the phone send-rate limit derived from the latest scheduled notification
func (repository *gormPhoneNotificationRepository) Schedule(
	ctx context.Context,
	messagesPerMinute uint,
	schedule *entities.MessageSendSchedule,
	notification *entities.PhoneNotification,
) error {
	ctx, span, _ := repository.tracer.StartWithLogger(ctx, repository.logger)
	defer span.End()

	now := time.Now().UTC()

	if messagesPerMinute == 0 {
		notification.ScheduledAt = repository.resolveScheduledAt(schedule, now)
		return repository.insert(ctx, notification)
	}

	err := crdbgorm.ExecuteTx(ctx, repository.db, nil, func(tx *gorm.DB) error {
		var lockedPhoneID string
		if err := tx.WithContext(ctx).
			Raw("SELECT id FROM phones WHERE id = ? FOR UPDATE", notification.PhoneID).
			Scan(&lockedPhoneID).Error; err != nil {
			return stacktrace.Propagate(err, "cannot lock phone [%s] for notification scheduling", notification.PhoneID)
		}
		if lockedPhoneID == "" {
			return stacktrace.NewError("phone [%s] does not exist while scheduling notification", notification.PhoneID)
		}

		// Anchor the rate limit on the tail of the immediate queue: the latest
		// notification for a message that has no exact send time. Immediate
		// notifications are allowed to be slightly in the future -- that is the
		// whole point of spacing them out -- so they must participate in the
		// anchor even though they are not due yet.
		//
		// Exact-time notifications are excluded. They can be days away, and
		// letting one of those anchor the queue pushed every immediate message
		// behind it, which stalled the phone for hours (a05b823). Filtering by
		// "due at or before now" instead fixed that stall but broke the rate
		// limit: every concurrent submitter anchored on the same past row and
		// received the same slot. On 2026-11-06 that delivered 750 notifications
		// in four minutes to a phone configured for 60/min, so the handset
		// queued far more messages than it could send before they expired.
		desiredAt := repository.resolveScheduledAt(schedule, now)

		var tail struct {
			ScheduledAt *time.Time
		}
		err := tx.WithContext(ctx).
			Table("phone_notifications AS pn").
			Select("pn.scheduled_at").
			// message_id is text in databases created before the entity was
			// switched to uuid, so cast it rather than comparing uuid = text.
			Joins("LEFT JOIN messages AS m ON m.id = pn.message_id::uuid").
			Where("pn.phone_id = ?", notification.PhoneID).
			Where("pn.status <> ?", entities.PhoneNotificationStatusCancelled).
			Where("m.id IS NULL OR m.scheduled_send_time IS NULL").
			Order("pn.scheduled_at DESC").
			Limit(1).
			Scan(&tail).
			Error
		if err != nil {
			return stacktrace.Propagate(
				err,
				"cannot fetch last notification with phone ID [%s]",
				notification.PhoneID,
			)
		}

		lastScheduledAt := tail.ScheduledAt

		notification.ScheduledAt = repository.resolveScheduledAt(
			schedule,
			nextScheduledAt(desiredAt, lastScheduledAt, messagesPerMinute),
		)

		if err = tx.WithContext(ctx).Create(notification).Error; err != nil {
			return stacktrace.Propagate(
				err,
				"cannot create new notification with id [%s] and schedule [%s]",
				notification.ID,
				notification.ScheduledAt.String(),
			)
		}

		return nil
	})
	if err != nil {
		return repository.tracer.WrapErrorSpan(
			span,
			stacktrace.Propagate(
				err,
				"cannot schedule phone notification with ID [%s]",
				notification.ID,
			),
		)
	}

	return nil
}

// notificationInterval returns the minimum spacing between two notifications
// for a phone allowed to send messagesPerMinute messages per minute. The one
// second floor keeps a phone configured above 60/min from scheduling a whole
// batch for the same instant, which would defeat the per-phone rate limit.
func notificationInterval(messagesPerMinute uint) time.Duration {
	interval := time.Minute / time.Duration(messagesPerMinute)
	if interval < time.Second {
		return time.Second
	}
	return interval
}

// nextScheduledAt returns the earliest time a notification may be sent, given
// the desired time and the latest notification scheduled at or before it. A nil
// lastScheduledAt means the new notification is the first in its time slot.
func nextScheduledAt(desiredAt time.Time, lastScheduledAt *time.Time, messagesPerMinute uint) time.Time {
	if lastScheduledAt == nil {
		return desiredAt
	}

	rateLimitedAt := lastScheduledAt.Add(notificationInterval(messagesPerMinute))
	if rateLimitedAt.After(desiredAt) {
		return rateLimitedAt
	}
	return desiredAt
}

// resolveScheduledAt returns the next time the notification is allowed to be sent.
// If no schedule is attached, the provided time is returned unchanged in UTC.
func (repository *gormPhoneNotificationRepository) resolveScheduledAt(
	schedule *entities.MessageSendSchedule,
	current time.Time,
) time.Time {
	if schedule == nil {
		return current.UTC()
	}

	return schedule.ResolveScheduledAt(current)
}

// insert stores a single phone notification.
func (repository *gormPhoneNotificationRepository) insert(
	ctx context.Context,
	notification *entities.PhoneNotification,
) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if err := repository.db.WithContext(ctx).Create(notification).Error; err != nil {
		return repository.tracer.WrapErrorSpan(
			span,
			stacktrace.Propagate(
				err,
				"cannot store notification with id [%s]",
				notification.ID,
			),
		)
	}

	return nil
}

// ScheduleExact stores a phone notification with an exact ScheduledAt time.
// It performs a dedupe check — if a pending notification for the same message already exists, it's a no-op.
func (repository *gormPhoneNotificationRepository) ScheduleExact(
	ctx context.Context,
	notification *entities.PhoneNotification,
) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	// Dedupe: check if a pending notification for this message already exists
	var count int64
	if err := repository.db.WithContext(ctx).
		Model(&entities.PhoneNotification{}).
		Where("message_id = ? AND status IN ?", notification.MessageID, []string{entities.PhoneNotificationStatusPending, entities.PhoneNotificationStatusProcessing}).
		Count(&count).Error; err != nil {
		return repository.tracer.WrapErrorSpan(
			span,
			stacktrace.Propagate(err, "cannot check for existing notification for message [%s]", notification.MessageID),
		)
	}

	if count > 0 {
		return nil
	}

	if err := repository.db.WithContext(ctx).Create(notification).Error; err != nil {
		return repository.tracer.WrapErrorSpan(
			span,
			stacktrace.Propagate(err, "cannot create exact-time notification with id [%s]", notification.ID),
		)
	}

	return nil
}
