package repositories

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm/clause"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/cockroachdb/cockroach-go/v2/crdb/crdbgorm"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"
	"gorm.io/gorm"
)

// gormMessageRepository is responsible for persisting entities.Message
type gormMessageRepository struct {
	logger telemetry.Logger
	tracer telemetry.Tracer
	db     *gorm.DB
}

// NewGormMessageRepository creates the GORM version of the MessageRepository
func NewGormMessageRepository(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	db *gorm.DB,
) MessageRepository {
	return &gormMessageRepository{
		logger: logger.WithService(fmt.Sprintf("%T", &gormMessageRepository{})),
		tracer: tracer,
		db:     db,
	}
}

func (repository *gormMessageRepository) DeleteAllForUser(ctx context.Context, userID entities.UserID) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if err := repository.db.WithContext(ctx).Where("user_id = ?", userID).Delete(&entities.Message{}).Error; err != nil {
		msg := fmt.Sprintf("cannot delete all [%T] for user with ID [%s]", &entities.Message{}, userID)
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return nil
}

// DeleteByOwnerAndContact deletes all the messages between and owner and a contact
func (repository *gormMessageRepository) DeleteByOwnerAndContact(ctx context.Context, userID entities.UserID, owner string, contact string) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	err := repository.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Where("owner = ?", owner).
		Where("contact = ?", contact).
		Delete(&entities.Message{}).
		Error
	if err != nil {
		msg := fmt.Sprintf("cannot delete messages between owner [%s] and contact [%s] for user with ID [%s]", owner, contact, userID)
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return nil
}

// Delete a message by the ID
func (repository *gormMessageRepository) Delete(ctx context.Context, userID entities.UserID, messageID uuid.UUID) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	err := repository.db.WithContext(ctx).Where("user_id = ?", userID).Where("id = ?", messageID).Delete(&entities.Message{}).Error
	if err != nil {
		msg := fmt.Sprintf("cannot delete message with ID [%s] for user with ID [%s]", messageID, userID)
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return nil
}

// Index entities.Message between 2 parties
func (repository *gormMessageRepository) Index(ctx context.Context, userID entities.UserID, owner string, contact string, params IndexParams) (*[]entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	query := repository.db.
		WithContext(ctx).
		Where("user_id = ?", userID).
		Where("owner = ?", owner).
		Where("contact =  ?", contact)
	if len(params.Query) > 0 {
		queryPattern := "%" + params.Query + "%"
		query.Where("content ILIKE ?", queryPattern)
	}

	messages := new([]entities.Message)
	if err := query.Order("order_timestamp DESC").Limit(params.Limit).Offset(params.Skip).Find(&messages).Error; err != nil {
		msg := fmt.Sprintf("cannot fetch messges with owner [%s] and contact [%s] and params [%+#v]", owner, contact, params)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return messages, nil
}

func (repository *gormMessageRepository) LastMessage(ctx context.Context, userID entities.UserID, owner string, contact string) (*entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	query := repository.db.
		WithContext(ctx).
		Where("user_id = ?", userID).
		Where("owner = ?", owner).
		Where("contact =  ?", contact)

	message := new(entities.Message)

	err := query.Order("order_timestamp DESC").First(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		msg := fmt.Sprintf("cannot get last message for [%s] with owner [%s] and contact [%s]", userID, owner, contact)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, ErrCodeNotFound, msg))
	}

	if err != nil {
		msg := fmt.Sprintf("cannot get last message for [%s] with owner [%s] and contact [%s]", userID, owner, contact)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return message, nil
}

func (repository *gormMessageRepository) Search(ctx context.Context, userID entities.UserID, owners []string, types []entities.MessageType, statuses []entities.MessageStatus, params IndexParams) ([]*entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	query := repository.db.
		WithContext(ctx).
		Where("user_id = ?", userID)

	if len(owners) > 0 {
		query = query.Where("owner IN ?", owners)
	}
	if len(types) > 0 {
		query = query.Where("type IN ?", types)
	}
	if len(statuses) > 0 {
		query = query.Where("status IN ?", statuses)
	}

	if len(params.Query) > 0 {
		queryPattern := "%" + params.Query + "%"
		subQuery := repository.db.Where("content ILIKE ?", queryPattern).
			Or("contact ILIKE ?", queryPattern).
			Or("failure_reason ILIKE ?", queryPattern).
			Or("request_id ILIKE ?", queryPattern)

		if _, err := uuid.Parse(params.Query); err == nil {
			subQuery = subQuery.Or("id = ?", params.Query)
		}

		query = query.Where(subQuery)
	}

	messages := make([]*entities.Message, 0, params.Limit)
	err := query.Order(repository.order(params, "created_at")).
		Limit(params.Limit).
		Offset(params.Skip).
		Find(&messages).
		Error
	if err != nil {
		msg := fmt.Sprintf("cannot search messages with for user [%s] params [%+#v]", userID, params)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return messages, nil
}

// GetBulkMessages fetches the last bulk message summaries for a user
func (repository *gormMessageRepository) GetBulkMessages(ctx context.Context, userID entities.UserID, limit int) ([]*entities.BulkMessage, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	orders := make([]*entities.BulkMessage, 0)
	err := repository.db.WithContext(ctx).Raw(`
		SELECT
			request_id,
			COUNT(*) as total,
			COUNT(*) FILTER (WHERE status = 'scheduled') as scheduled_count,
			COUNT(*) FILTER (WHERE status = 'pending') as pending_count,
			COUNT(*) FILTER (WHERE status = 'failed') as failed_count,
			COUNT(*) FILTER (WHERE status = 'expired') as expired_count,
			COUNT(*) FILTER (WHERE status = 'sent') as sent_count,
			COUNT(*) FILTER (WHERE status = 'delivered') as delivered_count,
			MIN(created_at) as created_at
		FROM messages
		WHERE user_id = ? AND request_id LIKE 'bulk-%'
		GROUP BY request_id
		ORDER BY MIN(created_at) DESC
		LIMIT ?
	`, userID, limit).Scan(&orders).Error
	if err != nil {
		msg := fmt.Sprintf("cannot fetch bulk message orders for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return orders, nil
}

// Store a new entities.Message
func (repository *gormMessageRepository) Store(ctx context.Context, message *entities.Message) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if err := repository.db.WithContext(ctx).Create(message).Error; err != nil {
		msg := fmt.Sprintf("cannot save message with ID [%s]", message.ID)
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return nil
}

// Load an entities.Message by ID
func (repository *gormMessageRepository) Load(ctx context.Context, userID entities.UserID, messageID uuid.UUID) (*entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	message := new(entities.Message)
	err := repository.db.WithContext(ctx).Where("user_id = ?", userID).Where("id = ?", messageID).First(message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		msg := fmt.Sprintf("message with ID [%s] and userID [%s] does not exist", messageID, userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, ErrCodeNotFound, msg))
	}

	if err != nil {
		msg := fmt.Sprintf("cannot load message with ID [%s]", messageID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return message, nil
}

// Update an entities.Message
func (repository *gormMessageRepository) Update(ctx context.Context, message *entities.Message) error {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if err := repository.db.WithContext(ctx).Save(message).Error; err != nil {
		msg := fmt.Sprintf("cannot update message with ID [%s]", message.ID)
		return repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return nil
}

// Expire atomically marks an outstanding message as expired.
func (repository *gormMessageRepository) Expire(ctx context.Context, userID entities.UserID, messageID uuid.UUID, timestamp time.Time) (bool, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	result := repository.db.WithContext(ctx).
		Model(&entities.Message{}).
		Where("id = ? AND user_id = ?", messageID, userID).
		Where("status IN ?", []entities.MessageStatus{
			entities.MessageStatusPending,
			entities.MessageStatusScheduled,
			entities.MessageStatusSending,
		}).
		Updates(map[string]interface{}{
			"status":          entities.MessageStatusExpired,
			"expired_at":      timestamp,
			"can_be_polled":   true,
			"expires_at":      nil,
			"order_timestamp": timestamp,
		})
	if result.Error != nil {
		msg := fmt.Sprintf("cannot expire message with ID [%s]", messageID)
		return false, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, msg))
	}

	return result.RowsAffected > 0, nil
}

// Cancel atomically marks an unsent message as cancelled.
func (repository *gormMessageRepository) Cancel(ctx context.Context, userID entities.UserID, messageID uuid.UUID, timestamp time.Time) (bool, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	result := repository.db.WithContext(ctx).
		Model(&entities.Message{}).
		Where("id = ? AND user_id = ?", messageID, userID).
		Where("status IN ?", []entities.MessageStatus{
			entities.MessageStatusPending,
			entities.MessageStatusScheduled,
		}).
		Updates(map[string]interface{}{
			"status":          entities.MessageStatusCancelled,
			"can_be_polled":   false,
			"expires_at":      nil,
			"order_timestamp": timestamp,
			"updated_at":      timestamp,
		})
	if result.Error != nil {
		msg := fmt.Sprintf("cannot cancel message with ID [%s]", messageID)
		return false, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, msg))
	}

	return result.RowsAffected > 0, nil
}

// Retry atomically resets a failed or expired message so it can be sent again.
//
// The old expiry is the reason a naive requeue never worked: the notification
// was scheduled, then the expiration worker immediately cancelled it because
// expires_at was still in the past. A retry therefore gets a fresh expiry and a
// clean attempt counter, exactly like a newly accepted message.
func (repository *gormMessageRepository) Retry(ctx context.Context, userID entities.UserID, messageID uuid.UUID, timestamp time.Time, expiresAt time.Time) (bool, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	result := repository.db.WithContext(ctx).
		Model(&entities.Message{}).
		Where("id = ? AND user_id = ?", messageID, userID).
		Where("status IN ?", []entities.MessageStatus{
			entities.MessageStatusFailed,
			entities.MessageStatusExpired,
		}).
		Updates(map[string]interface{}{
			"status":                    entities.MessageStatusPending,
			"send_attempt_count":        0,
			"last_attempted_at":         nil,
			"notification_scheduled_at": nil,
			"expires_at":                expiresAt,
			"expired_at":                nil,
			"failed_at":                 nil,
			"failure_reason":            nil,
			"can_be_polled":             false,
			"order_timestamp":           timestamp,
			"updated_at":                timestamp,
		})
	if result.Error != nil {
		msg := fmt.Sprintf("cannot retry message with ID [%s]", messageID)
		return false, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, msg))
	}

	return result.RowsAffected > 0, nil
}

// IndexExpirationCandidates returns outstanding messages whose expiration time has passed.
func (repository *gormMessageRepository) IndexExpirationCandidates(ctx context.Context, now time.Time, limit int) ([]*entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	messages := make([]*entities.Message, 0)
	err := repository.db.WithContext(ctx).
		Where("expires_at IS NOT NULL").
		Where("expires_at <= ?", now).
		Where("status IN ?", []entities.MessageStatus{
			entities.MessageStatusPending,
			entities.MessageStatusScheduled,
			entities.MessageStatusSending,
		}).
		Order("expires_at ASC").
		Limit(limit).
		Find(&messages).Error
	if err != nil {
		msg := fmt.Sprintf("cannot fetch expiration candidates before [%s]", now)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return messages, nil
}

// IndexPendingWithoutNotification returns messages awaiting pickup that have no notification.
func (repository *gormMessageRepository) IndexPendingWithoutNotification(ctx context.Context, createdBefore time.Time, limit int) ([]*entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	messages := make([]*entities.Message, 0)
	err := repository.db.WithContext(ctx).
		Table("messages AS m").
		Select("m.*").
		Joins("LEFT JOIN phone_notifications AS n ON n.message_id = m.id::text").
		Where("m.status IN ?", []entities.MessageStatus{
			entities.MessageStatusPending,
			entities.MessageStatusScheduled,
		}).
		Where("m.created_at < ?", createdBefore).
		Where("n.id IS NULL").
		Where(`NOT EXISTS (
			SELECT 1
			FROM bulk_csv_send_recipients r
			JOIN bulk_csv_sends s ON s.id = r.send_id
			WHERE r.message_id = m.id AND s.status = ?
		)`, entities.BulkCSVSendStatusPaused).
		Order("m.created_at ASC").
		Limit(limit).
		Scan(&messages).Error
	if err != nil {
		msg := fmt.Sprintf("cannot fetch messages without notifications before [%s]", createdBefore)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	return messages, nil
}

// ClearExpiry disarms the expiry timer for a set of in-flight messages.
func (repository *gormMessageRepository) ClearExpiry(ctx context.Context, userID entities.UserID, messageIDs []uuid.UUID) (int64, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if len(messageIDs) == 0 {
		return 0, nil
	}

	result := repository.db.WithContext(ctx).
		Model(&entities.Message{}).
		Where("user_id = ? AND id IN ?", userID, messageIDs).
		Where("status IN ?", []entities.MessageStatus{
			entities.MessageStatusPending,
			entities.MessageStatusScheduled,
			entities.MessageStatusSending,
		}).
		Updates(map[string]interface{}{
			"expires_at": nil,
			"updated_at": time.Now().UTC(),
		})
	if result.Error != nil {
		return 0, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot clear expiry for [%d] messages", len(messageIDs)))
	}
	return result.RowsAffected, nil
}

// SetExpiry re-arms the expiry timer for a set of in-flight messages.
func (repository *gormMessageRepository) SetExpiry(ctx context.Context, userID entities.UserID, messageIDs []uuid.UUID, expiresAt time.Time) (int64, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	if len(messageIDs) == 0 {
		return 0, nil
	}

	result := repository.db.WithContext(ctx).
		Model(&entities.Message{}).
		Where("user_id = ? AND id IN ?", userID, messageIDs).
		Where("status IN ?", []entities.MessageStatus{
			entities.MessageStatusPending,
			entities.MessageStatusScheduled,
			entities.MessageStatusSending,
		}).
		Updates(map[string]interface{}{
			"expires_at": expiresAt,
			"updated_at": time.Now().UTC(),
		})
	if result.Error != nil {
		return 0, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot set expiry for [%d] messages", len(messageIDs)))
	}
	return result.RowsAffected, nil
}

// GetOutstanding fetches messages that still to be sent to the phone
func (repository *gormMessageRepository) GetOutstanding(ctx context.Context, userID entities.UserID, messageID uuid.UUID, phoneNumbers []string) (*entities.Message, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	message := new(entities.Message)
	err := crdbgorm.ExecuteTx(ctx, repository.db, nil,
		func(tx *gorm.DB) error {
			query := tx.WithContext(ctx).Model(message).
				Clauses(clause.Returning{}).
				Where("user_id = ?", userID).
				Where("id = ?", messageID)

			if len(phoneNumbers) > 0 {
				query = query.Where("owner IN ?", phoneNumbers)
			}

			return query.Where(repository.db.Where("status = ?", entities.MessageStatusScheduled).Or("status = ?", entities.MessageStatusPending).Or("status = ?", entities.MessageStatusExpired)).
				Update("status", entities.MessageStatusSending).Error
		},
	)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		msg := fmt.Sprintf("outstanding message with ID [%s] and userID [%s] does not exist", messageID, userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.PropagateWithCode(err, ErrCodeNotFound, msg))
	}

	if err != nil {
		msg := fmt.Sprintf("cannot fetch outstanding message with userID [%s] and messageID [%s]", userID, messageID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	if message == nil || message.ID == uuid.Nil {
		msg := fmt.Sprintf("outstanding message with ID [%s] and userID [%s] does not exist", messageID, userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeNotFound, msg))
	}

	return message, nil
}

func (repository *gormMessageRepository) order(params IndexParams, defaultSortBy string) string {
	sortBy := defaultSortBy
	if len(params.SortBy) > 0 {
		sortBy = params.SortBy
	}

	direction := "ASC"
	if params.SortDescending {
		direction = "DESC"
	}

	return fmt.Sprintf("%s %s", sortBy, direction)
}

// GetWorkspaceStats returns aggregated statistics for a workspace (API user).
func (repository *gormMessageRepository) GetWorkspaceStats(ctx context.Context, userID entities.UserID) (*WorkspaceStats, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	stats := &WorkspaceStats{}

	// Get phone count
	var phonesTotal, phonesRegistered int64
	if err := repository.db.WithContext(ctx).Model(&entities.Phone{}).
		Where("user_id = ?", userID).
		Count(&phonesTotal).Error; err != nil {
		msg := fmt.Sprintf("cannot count phones for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.PhonesTotal = int(phonesTotal)

	if err := repository.db.WithContext(ctx).Model(&entities.Phone{}).
		Where("user_id = ? AND fcm_token IS NOT NULL AND fcm_token != ''", userID).
		Count(&phonesRegistered).Error; err != nil {
		msg := fmt.Sprintf("cannot count registered phones for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.PhonesRegistered = int(phonesRegistered)

	// Get message stats (7 days)
	sevenDaysAgo := time.Now().Add(-7 * 24 * time.Hour)
	var sent7d, failed7d, pending7d int64
	if err := repository.db.WithContext(ctx).Model(&entities.Message{}).
		Where("user_id = ? AND status = ? AND created_at >= ?", userID, entities.MessageStatusSent, sevenDaysAgo).
		Count(&sent7d).Error; err != nil {
		msg := fmt.Sprintf("cannot count sent messages for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.MessagesSent7d = int(sent7d)

	if err := repository.db.WithContext(ctx).Model(&entities.Message{}).
		Where("user_id = ? AND status = ? AND created_at >= ?", userID, entities.MessageStatusFailed, sevenDaysAgo).
		Count(&failed7d).Error; err != nil {
		msg := fmt.Sprintf("cannot count failed messages for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.MessagesFailed7d = int(failed7d)

	if err := repository.db.WithContext(ctx).Model(&entities.Message{}).
		Where("user_id = ? AND (status = ? OR status = ?) AND created_at >= ?", userID, entities.MessageStatusPending, entities.MessageStatusScheduled, sevenDaysAgo).
		Count(&pending7d).Error; err != nil {
		msg := fmt.Sprintf("cannot count pending messages for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.MessagesPending = int(pending7d)

	// Get opt-outs (7 days) - from bulk_opt_outs table
	var optOuts7d int64
	if err := repository.db.WithContext(ctx).Model(&entities.BulkOptOut{}).
		Where("user_id = ? AND created_at >= ?", userID, sevenDaysAgo).
		Count(&optOuts7d).Error; err != nil {
		msg := fmt.Sprintf("cannot count opt-outs for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.OptOuts7d = int(optOuts7d)

	// Get CSV file stats
	var csvFiles int64
	if err := repository.db.WithContext(ctx).Model(&entities.BulkCSVFile{}).
		Where("user_id = ? AND deleted_at IS NULL", userID).
		Count(&csvFiles).Error; err != nil {
		msg := fmt.Sprintf("cannot count CSV files for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.CsvFiles = int(csvFiles)

	var totalContacts int64
	if err := repository.db.WithContext(ctx).Model(&entities.BulkCSVFile{}).
		Where("user_id = ? AND deleted_at IS NULL", userID).
		Select("COALESCE(SUM(row_count), 0)").
		Scan(&totalContacts).Error; err != nil {
		msg := fmt.Sprintf("cannot sum contacts for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}
	stats.CsvContacts = int(totalContacts)

	return stats, nil
}

// GetWebhookTest returns recent inbound webhook payloads for testing.
func (repository *gormMessageRepository) GetWebhookTest(ctx context.Context, userID entities.UserID, limit int) ([]WebhookTestPayload, error) {
	ctx, span := repository.tracer.Start(ctx)
	defer span.End()

	// Query the phone_received_events table for recent inbound messages
	type InboundEvent struct {
		MessageID   string    `json:"message_id"`
		From        string    `json:"from"`
		To          string    `json:"to"`
		Content     string    `json:"content"`
		WorkspaceID string    `json:"workspace_id"`
		ReceivedAt  time.Time `json:"received_at"`
	}

	var events []InboundEvent
	err := repository.db.WithContext(ctx).
		Table("messages AS e").
		Select("e.id as message_id, e.owner as \"from\", e.contact as \"to\", e.content, e.user_id as workspace_id, e.created_at as received_at").
		Where("e.user_id = ? AND e.type = ?", userID, "mobile-originated").
		Order("e.created_at DESC").
		Limit(limit).
		Scan(&events).Error

	if err != nil {
		msg := fmt.Sprintf("cannot fetch inbound events for user [%s]", userID)
		return nil, repository.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, msg))
	}

	payloads := make([]WebhookTestPayload, len(events))
	for i, e := range events {
		payloads[i] = WebhookTestPayload{
			MessageID:   e.MessageID,
			From:        e.From,
			To:          e.To,
			Content:     e.Content,
			WorkspaceID: e.WorkspaceID,
			ReceivedAt:  e.ReceivedAt,
		}
	}

	return payloads, nil
}
