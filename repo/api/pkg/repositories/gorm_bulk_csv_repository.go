package repositories

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"
	"gorm.io/gorm"
)

// ErrCodeConflict is returned when an optimistic update fails.
const ErrCodeConflict = stacktrace.ErrorCode(1001)

// ErrCodeDuplicateRecipient is returned when a phone number is already claimed by another CSV file.
const ErrCodeDuplicateRecipient = stacktrace.ErrorCode(1002)

// BulkCSVContentFile is one file updated by an all-or-nothing content apply.
type BulkCSVContentFile struct {
	File             *entities.BulkCSVFile
	Rows             []*entities.BulkCSVRow
	ExpectedRevision uint
}

// BulkCSVMessageRef identifies a message owned by a bulk send recipient.
type BulkCSVMessageRef struct {
	MessageID    uuid.UUID
	Sender       string
	NeverFetched bool
}

// BulkCSVRepository loads and persists saved CSV batches and opt-outs.
type BulkCSVRepository interface {
	CreateFile(ctx context.Context, file *entities.BulkCSVFile, rows []*entities.BulkCSVRow) error
	IndexFiles(ctx context.Context, userID entities.UserID, limit int, offset int) ([]entities.BulkCSVFile, int64, error)
	SummarizeFiles(ctx context.Context, userID entities.UserID) ([]entities.BulkCSVFileSummary, int64, error)
	ContactLocations(ctx context.Context, userID entities.UserID, phoneNumbers []string) (map[string][]entities.BulkCSVContactLocation, error)
	LoadFile(ctx context.Context, userID entities.UserID, fileID uuid.UUID, withRows bool) (*entities.BulkCSVFile, error)
	UpdateFile(ctx context.Context, file *entities.BulkCSVFile, rows []*entities.BulkCSVRow, expectedRevision uint) error
	ApplyContentToFiles(ctx context.Context, userID entities.UserID, files []BulkCSVContentFile) error
	RecipientOwners(ctx context.Context, userID entities.UserID, phoneNumbers []string, excludeFileID uuid.UUID) (map[string]string, error)
	VerifyFileClaims(ctx context.Context, userID entities.UserID, fileID uuid.UUID) error
	UpdateFileMeta(ctx context.Context, userID entities.UserID, fileID uuid.UUID, status string, lastSentAt *time.Time) error
	DeleteFile(ctx context.Context, userID entities.UserID, fileID uuid.UUID) error
	StoreSend(ctx context.Context, send *entities.BulkCSVSend) error
	StoreSendWithRecipients(ctx context.Context, send *entities.BulkCSVSend, recipients []*entities.BulkCSVSendRecipient) error
	UpdateSend(ctx context.Context, send *entities.BulkCSVSend) error
	LoadSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*entities.BulkCSVSend, error)
	LoadSendByIdempotencyKey(ctx context.Context, userID entities.UserID, key string) (*entities.BulkCSVSend, error)
	LoadActiveSendForFile(ctx context.Context, userID entities.UserID, fileID uuid.UUID) (*entities.BulkCSVSend, error)
	ActiveSendsByFileIDs(ctx context.Context, userID entities.UserID, fileIDs []uuid.UUID) (map[uuid.UUID]*entities.BulkCSVSend, error)
	IndexSends(ctx context.Context, userID entities.UserID, fileID uuid.UUID) ([]entities.BulkCSVSend, error)
	ClaimRecipients(ctx context.Context, now time.Time, limit int, workerID string) ([]entities.BulkCSVSendRecipient, error)
	MarkRecipientScheduled(ctx context.Context, recipientID uuid.UUID, workerID string, messageID uuid.UUID, timestamp time.Time) (bool, error)
	MarkRecipientRetry(ctx context.Context, recipientID uuid.UUID, workerID string, scheduledAt time.Time, lastError string, timestamp time.Time) (bool, error)
	MarkRecipientFailed(ctx context.Context, recipientID uuid.UUID, workerID string, lastError string, timestamp time.Time) (bool, error)
	RecoverStaleRecipients(ctx context.Context, staleBefore time.Time, maxAttempts uint, timestamp time.Time) ([]uuid.UUID, error)
	RefreshSendCounts(ctx context.Context, sendID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSend, error)
	IndexRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, status string, limit int, offset int) ([]entities.BulkCSVSendRecipient, int64, error)
	LoadRecipient(ctx context.Context, userID entities.UserID, recipientID uuid.UUID) (*entities.BulkCSVSendRecipient, error)
	RetryRecipient(ctx context.Context, userID entities.UserID, recipientID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSendRecipient, error)
	RetryFailedRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) ([]entities.BulkCSVSendRecipient, error)
	CancelRecipient(ctx context.Context, userID entities.UserID, recipientID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSendRecipient, error)
	UpdateRecipientByMessageID(ctx context.Context, userID entities.UserID, messageID uuid.UUID, status string, timestamp time.Time, lastError string) (*entities.BulkCSVSendRecipient, error)

	// Pause, resume and cancel.
	PauseSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID, reason string, timestamp time.Time) (*entities.BulkCSVSend, error)
	ResumeSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSend, error)
	CancelSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSend, error)
	CancelSendRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) ([]entities.BulkCSVSendRecipient, error)
	MarkSendProgress(ctx context.Context, sendID uuid.UUID, timestamp time.Time) error
	MarkSendFailure(ctx context.Context, sendID uuid.UUID, timestamp time.Time) error
	StalledSends(ctx context.Context, idleBefore time.Time, failureStreak int, now time.Time, limit int) ([]entities.BulkCSVSend, error)
	UnnotifiedPausedSends(ctx context.Context, limit int) ([]entities.BulkCSVSend, error)
	ClaimPauseNotification(ctx context.Context, sendID uuid.UUID, timestamp time.Time) (bool, error)
	ClearPauseNotification(ctx context.Context, sendID uuid.UUID) error
	RespacePendingNotifications(ctx context.Context, sendID uuid.UUID, timestamp time.Time) error
	ListMessageRefs(ctx context.Context, sendID uuid.UUID) ([]BulkCSVMessageRef, error)
	UpsertOptOut(ctx context.Context, optOut *entities.BulkOptOut) error
	DeleteOptOut(ctx context.Context, userID entities.UserID, phoneNumber string) error
	IndexOptOuts(ctx context.Context, userID entities.UserID) ([]entities.BulkOptOut, error)
	OptOutSet(ctx context.Context, userID entities.UserID, phoneNumbers []string) (map[string]bool, error)
}

type gormBulkCSVRepository struct {
	logger telemetry.Logger
	tracer telemetry.Tracer
	db     *gorm.DB
}

// NewGormBulkCSVRepository creates a new GORM-backed BulkCSVRepository.
func NewGormBulkCSVRepository(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	db *gorm.DB,
) BulkCSVRepository {
	return &gormBulkCSVRepository{
		logger: logger.WithService(fmt.Sprintf("%T", &gormBulkCSVRepository{})),
		tracer: tracer,
		db:     db,
	}
}

func (r *gormBulkCSVRepository) CreateFile(ctx context.Context, file *entities.BulkCSVFile, rows []*entities.BulkCSVRow) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Rows").Create(file).Error; err != nil {
			return err
		}
		if len(rows) > 0 {
			if err := tx.CreateInBatches(rows, 200).Error; err != nil {
				return err
			}
		}
		return createRecipientClaimsTx(tx, file.UserID, file.ID, rows)
	})
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot create bulk CSV file [%s]", file.ID))
	}
	return nil
}

func (r *gormBulkCSVRepository) ApplyContentToFiles(ctx context.Context, userID entities.UserID, files []BulkCSVContentFile) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, file := range files {
			if file.File.UserID != userID {
				return stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV file [%s] not found for user [%s]", file.File.ID, userID)
			}
			if err := replaceFileRowsTx(tx, file.File, file.Rows, file.ExpectedRevision); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot apply content to bulk CSV files"))
	}
	return nil
}

func (r *gormBulkCSVRepository) RecipientOwners(ctx context.Context, userID entities.UserID, phoneNumbers []string, excludeFileID uuid.UUID) (map[string]string, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	owners := make(map[string]string)
	if len(phoneNumbers) == 0 {
		return owners, nil
	}

	type ownerRow struct {
		PhoneNumber string
		FileID      uuid.UUID
		Name        string
	}
	rows := make([]ownerRow, 0)
	query := r.db.WithContext(ctx).
		Table("bulk_csv_rows AS r").
		Select("r.phone_number, r.file_id, f.name").
		Joins("JOIN bulk_csv_files AS f ON f.id = r.file_id").
		Where("f.user_id = ?", userID).
		Where("f.deleted_at IS NULL").
		Where("r.phone_number IN ?", phoneNumbers)
	if excludeFileID != uuid.Nil {
		query = query.Where("r.file_id <> ?", excludeFileID)
	}
	if err := query.Scan(&rows).Error; err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot find recipient owners for user [%s]", userID))
	}
	for _, row := range rows {
		if _, exists := owners[row.PhoneNumber]; !exists {
			owners[row.PhoneNumber] = row.Name
		}
	}
	return owners, nil
}

func (r *gormBulkCSVRepository) VerifyFileClaims(ctx context.Context, userID entities.UserID, fileID uuid.UUID) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	var missing int64
	err := r.db.WithContext(ctx).
		Table("bulk_csv_rows AS r").
		Joins("LEFT JOIN bulk_csv_recipient_claims AS c ON c.user_id = ? AND c.phone_number = r.phone_number AND c.file_id = r.file_id", userID).
		Where("r.file_id = ?", fileID).
		Where("r.phone_number <> ''").
		Where("c.id IS NULL").
		Count(&missing).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot verify recipient claims for CSV file [%s]", fileID))
	}
	if missing > 0 {
		return r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeDuplicateRecipient, "recipient ownership is out of date for CSV file [%s]", fileID))
	}
	return nil
}

func (r *gormBulkCSVRepository) IndexFiles(ctx context.Context, userID entities.UserID, limit int, offset int) ([]entities.BulkCSVFile, int64, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	files := make([]entities.BulkCSVFile, 0)
	var total int64
	if err := r.db.WithContext(ctx).Model(&entities.BulkCSVFile{}).Where("user_id = ?", userID).Count(&total).Error; err != nil {
		return nil, 0, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot count bulk CSV files for user [%s]", userID))
	}
	if err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("updated_at DESC").Limit(limit).Offset(offset).Find(&files).Error; err != nil {
		return nil, 0, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot index bulk CSV files for user [%s]", userID))
	}
	return files, total, nil
}

func (r *gormBulkCSVRepository) SummarizeFiles(ctx context.Context, userID entities.UserID) ([]entities.BulkCSVFileSummary, int64, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	summaries := make([]entities.BulkCSVFileSummary, 0)
	err := r.db.WithContext(ctx).Raw(`
		WITH file_rows AS (
			SELECT f.id, f.name, f.original_filename, f.status, f.default_sender,
			       f.default_content, f.source_headers, f.last_sent_at, f.updated_at,
			       COUNT(r.id) AS row_count,
			       COUNT(r.id) FILTER (WHERE r.validation_error = '') AS valid_count,
			       COUNT(r.id) FILTER (WHERE r.validation_error <> '') AS invalid_count,
			       COUNT(DISTINCT NULLIF(r.phone_number, '')) AS unique_count,
			       COUNT(r.id) FILTER (WHERE r.content_override IS NOT NULL AND r.content_override <> '') AS content_override_count
			  FROM bulk_csv_files f
			  LEFT JOIN bulk_csv_rows r ON r.file_id = f.id
			 WHERE f.user_id = ? AND f.deleted_at IS NULL
			 GROUP BY f.id
		),
		cross_file_duplicates AS (
			SELECT r.file_id, COUNT(*) AS cross_file_duplicate_count
			  FROM bulk_csv_rows r
			  JOIN bulk_csv_files f ON f.id = r.file_id AND f.user_id = ? AND f.deleted_at IS NULL
			 WHERE r.phone_number <> ''
			   AND EXISTS (
			     SELECT 1
			       FROM bulk_csv_rows other_row
			       JOIN bulk_csv_files other_file ON other_file.id = other_row.file_id
			      WHERE other_file.user_id = ?
			        AND other_file.deleted_at IS NULL
			        AND other_row.file_id <> r.file_id
			        AND other_row.phone_number = r.phone_number
			   )
			 GROUP BY r.file_id
		)
		SELECT f.id, f.name, f.original_filename, f.status, f.row_count, f.valid_count,
		       f.invalid_count, f.unique_count,
		       COALESCE(d.cross_file_duplicate_count, 0) AS cross_file_duplicate_count,
		       f.content_override_count, f.default_sender, f.source_headers,
		       f.default_content, f.last_sent_at, f.updated_at
		  FROM file_rows f
		  LEFT JOIN cross_file_duplicates d ON d.file_id = f.id
		 ORDER BY f.updated_at DESC
	`, userID, userID, userID).Scan(&summaries).Error
	if err != nil {
		return nil, 0, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot summarize bulk CSV files for user [%s]", userID))
	}

	var totalUnique int64
	err = r.db.WithContext(ctx).Raw(`
		SELECT COUNT(DISTINCT NULLIF(r.phone_number, ''))
		  FROM bulk_csv_rows r
		  JOIN bulk_csv_files f ON f.id = r.file_id
		 WHERE f.user_id = ? AND f.deleted_at IS NULL
	`, userID).Scan(&totalUnique).Error
	if err != nil {
		return nil, 0, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot count unique contacts for user [%s]", userID))
	}
	return summaries, totalUnique, nil
}

func (r *gormBulkCSVRepository) ContactLocations(ctx context.Context, userID entities.UserID, phoneNumbers []string) (map[string][]entities.BulkCSVContactLocation, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	locations := make(map[string][]entities.BulkCSVContactLocation, len(phoneNumbers))
	if len(phoneNumbers) == 0 {
		return locations, nil
	}
	type locationRow struct {
		PhoneNumber string
		FileID      uuid.UUID
		Name        string
		Position    int
		UpdatedAt   time.Time
	}
	rows := make([]locationRow, 0)
	err := r.db.WithContext(ctx).Raw(`
		SELECT DISTINCT r.phone_number, f.id AS file_id, f.name, r.position, f.updated_at
		  FROM bulk_csv_rows r
		  JOIN bulk_csv_files f ON f.id = r.file_id
		 WHERE f.user_id = ? AND f.deleted_at IS NULL
		   AND r.phone_number IN ?
		 ORDER BY f.updated_at DESC, r.position ASC
	`, userID, phoneNumbers).Scan(&rows).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot find contact locations for user [%s]", userID))
	}
	for _, row := range rows {
		locations[row.PhoneNumber] = append(locations[row.PhoneNumber], entities.BulkCSVContactLocation{
			FileID:   row.FileID,
			Name:     row.Name,
			Position: row.Position + 1,
		})
	}
	return locations, nil
}

func (r *gormBulkCSVRepository) LoadFile(ctx context.Context, userID entities.UserID, fileID uuid.UUID, withRows bool) (*entities.BulkCSVFile, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	file := new(entities.BulkCSVFile)
	query := r.db.WithContext(ctx).Where("user_id = ?", userID).Where("id = ?", fileID)
	if withRows {
		query = query.Preload("Rows", func(db *gorm.DB) *gorm.DB {
			return db.Order("position ASC")
		})
	}
	err := query.First(file).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV file [%s] not found for user [%s]", fileID, userID))
	}
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load bulk CSV file [%s]", fileID))
	}
	return file, nil
}

func (r *gormBulkCSVRepository) UpdateFile(ctx context.Context, file *entities.BulkCSVFile, rows []*entities.BulkCSVRow, expectedRevision uint) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return replaceFileRowsTx(tx, file, rows, expectedRevision)
	})
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot update bulk CSV file [%s]", file.ID))
	}
	return nil
}

func (r *gormBulkCSVRepository) UpdateFileMeta(ctx context.Context, userID entities.UserID, fileID uuid.UUID, status string, lastSentAt *time.Time) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	updates := map[string]any{"status": status}
	if lastSentAt != nil {
		updates["last_sent_at"] = *lastSentAt
	}
	err := r.db.WithContext(ctx).Model(&entities.BulkCSVFile{}).
		Where("user_id = ?", userID).
		Where("id = ?", fileID).
		Updates(updates).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot update bulk CSV file metadata [%s]", fileID))
	}
	return nil
}

func (r *gormBulkCSVRepository) DeleteFile(ctx context.Context, userID entities.UserID, fileID uuid.UUID) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		file := new(entities.BulkCSVFile)
		err := tx.Where("user_id = ?", userID).Where("id = ?", fileID).First(file).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV file [%s] not found for user [%s]", fileID, userID)
		}
		if err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", userID).Where("file_id = ?", fileID).Delete(&entities.BulkCSVRecipientClaim{}).Error; err != nil {
			return err
		}
		return tx.Delete(file).Error
	})
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot delete bulk CSV file [%s]", fileID))
	}
	return nil
}

func (r *gormBulkCSVRepository) StoreSend(ctx context.Context, send *entities.BulkCSVSend) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	if err := r.db.WithContext(ctx).Create(send).Error; err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot store bulk CSV send [%s]", send.ID))
	}
	return nil
}

// StoreSendWithRecipients stores a send and its recipients atomically.
func (r *gormBulkCSVRepository) StoreSendWithRecipients(ctx context.Context, send *entities.BulkCSVSend, recipients []*entities.BulkCSVSendRecipient) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(send).Error; err != nil {
			return err
		}
		if len(recipients) == 0 {
			return nil
		}
		return tx.CreateInBatches(recipients, 100).Error
	})
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot store bulk CSV send [%s] with recipients", send.ID))
	}
	return nil
}

func (r *gormBulkCSVRepository) UpdateSend(ctx context.Context, send *entities.BulkCSVSend) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Model(&entities.BulkCSVSend{}).
		Where("id = ?", send.ID).
		Updates(map[string]any{
			"status":               send.Status,
			"queued":               send.Queued,
			"failed":               send.Failed,
			"scheduled":            send.Scheduled,
			"suppressed":           send.Suppressed,
			"sent":                 send.Sent,
			"delivered":            send.Delivered,
			"expired":              send.Expired,
			"cancelled":            send.Cancelled,
			"completed_at":         send.CompletedAt,
			"pause_reason":         send.PauseReason,
			"paused_at":            send.PausedAt,
			"last_progress_at":     send.LastProgressAt,
			"paused_notified_at":   send.PausedNotifiedAt,
			"consecutive_failures": send.ConsecutiveFailures,
			"remaining":            send.Remaining,
		}).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot update bulk CSV send [%s]", send.ID))
	}
	return nil
}

func (r *gormBulkCSVRepository) LoadSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	send := new(entities.BulkCSVSend)
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Where("id = ?", sendID).First(send).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV send [%s] not found", sendID))
	}
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load bulk CSV send [%s]", sendID))
	}
	return send, nil
}

func (r *gormBulkCSVRepository) LoadSendByIdempotencyKey(ctx context.Context, userID entities.UserID, key string) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	send := new(entities.BulkCSVSend)
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Where("idempotency_key = ?", key).First(send).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV send with idempotency key [%s] not found", key))
	}
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load bulk CSV send with idempotency key [%s]", key))
	}
	return send, nil
}

func (r *gormBulkCSVRepository) IndexSends(ctx context.Context, userID entities.UserID, fileID uuid.UUID) ([]entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	sends := make([]entities.BulkCSVSend, 0)
	err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Where("file_id = ?", fileID).
		Order("created_at DESC").
		Find(&sends).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot index bulk CSV sends for file [%s]", fileID))
	}
	return sends, nil
}

// LoadActiveSendForFile returns the queue/sending/paused send for a file, if any.
func (r *gormBulkCSVRepository) LoadActiveSendForFile(ctx context.Context, userID entities.UserID, fileID uuid.UUID) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	send := new(entities.BulkCSVSend)
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND file_id = ?", userID, fileID).
		Where("status IN ?", []string{
			entities.BulkCSVSendStatusQueued,
			entities.BulkCSVSendStatusSending,
			entities.BulkCSVSendStatusPaused,
		}).
		Order("created_at DESC").
		First(send).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load active bulk CSV send for file [%s]", fileID))
	}
	return send, nil
}

// ActiveSendsByFileIDs returns the active send for each file in one query.
func (r *gormBulkCSVRepository) ActiveSendsByFileIDs(ctx context.Context, userID entities.UserID, fileIDs []uuid.UUID) (map[uuid.UUID]*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := make(map[uuid.UUID]*entities.BulkCSVSend, len(fileIDs))
	if len(fileIDs) == 0 {
		return result, nil
	}

	sends := make([]entities.BulkCSVSend, 0)
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND file_id IN ?", userID, fileIDs).
		Where("status IN ?", []string{
			entities.BulkCSVSendStatusQueued,
			entities.BulkCSVSendStatusSending,
			entities.BulkCSVSendStatusPaused,
		}).
		Order("created_at DESC").
		Find(&sends).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load active bulk CSV sends for user [%s]", userID))
	}
	for i := range sends {
		if _, exists := result[sends[i].FileID]; exists {
			continue
		}
		copied := sends[i]
		result[copied.FileID] = &copied
	}
	return result, nil
}

// ClaimRecipients atomically claims due recipients for processing.
func (r *gormBulkCSVRepository) ClaimRecipients(ctx context.Context, now time.Time, limit int, workerID string) ([]entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	recipients := make([]entities.BulkCSVSendRecipient, 0)
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_send_recipients
		SET status = ?, attempts = attempts + 1, locked_at = ?, locked_by = ?, updated_at = ?
		WHERE id IN (
			SELECT id FROM bulk_csv_send_recipients
			WHERE status = ? AND (scheduled_at IS NULL OR scheduled_at <= ?)
			  AND EXISTS (
				SELECT 1 FROM bulk_csv_sends s
				WHERE s.id = bulk_csv_send_recipients.send_id
				  AND s.status IN (?, ?)
			  )
			ORDER BY scheduled_at ASC NULLS FIRST, created_at ASC
			LIMIT ?
			FOR UPDATE SKIP LOCKED
		)
		RETURNING *`,
		entities.BulkCSVRecipientStatusSubmitting,
		now,
		workerID,
		now,
		entities.BulkCSVRecipientStatusQueued,
		now,
		entities.BulkCSVSendStatusQueued,
		entities.BulkCSVSendStatusSending,
		limit,
	).Scan(&recipients).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot claim bulk CSV recipients"))
	}
	return recipients, nil
}

// MarkRecipientScheduled records that a recipient was accepted by the message pipeline.
func (r *gormBulkCSVRepository) MarkRecipientScheduled(ctx context.Context, recipientID uuid.UUID, workerID string, messageID uuid.UUID, timestamp time.Time) (bool, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("id = ? AND status = ? AND locked_by = ?", recipientID, entities.BulkCSVRecipientStatusSubmitting, workerID).
		Updates(map[string]any{
			"status":       entities.BulkCSVRecipientStatusScheduled,
			"message_id":   messageID,
			"scheduled_at": nil,
			"last_error":   "",
			"locked_at":    nil,
			"locked_by":    "",
			"updated_at":   timestamp,
		})
	if result.Error != nil {
		return false, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot mark bulk CSV recipient [%s] as scheduled", recipientID))
	}
	return result.RowsAffected > 0, nil
}

// MarkRecipientRetry releases a recipient and schedules another submission attempt.
func (r *gormBulkCSVRepository) MarkRecipientRetry(ctx context.Context, recipientID uuid.UUID, workerID string, scheduledAt time.Time, lastError string, timestamp time.Time) (bool, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("id = ? AND status = ? AND locked_by = ?", recipientID, entities.BulkCSVRecipientStatusSubmitting, workerID).
		Updates(map[string]any{
			"status":       entities.BulkCSVRecipientStatusQueued,
			"scheduled_at": scheduledAt,
			"last_error":   lastError,
			"locked_at":    nil,
			"locked_by":    "",
			"updated_at":   timestamp,
		})
	if result.Error != nil {
		return false, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot schedule retry for bulk CSV recipient [%s]", recipientID))
	}
	return result.RowsAffected > 0, nil
}

// MarkRecipientFailed marks a recipient as permanently failed.
func (r *gormBulkCSVRepository) MarkRecipientFailed(ctx context.Context, recipientID uuid.UUID, workerID string, lastError string, timestamp time.Time) (bool, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("id = ? AND status = ? AND locked_by = ?", recipientID, entities.BulkCSVRecipientStatusSubmitting, workerID).
		Updates(map[string]any{
			"status":       entities.BulkCSVRecipientStatusFailed,
			"scheduled_at": nil,
			"last_error":   lastError,
			"locked_at":    nil,
			"locked_by":    "",
			"updated_at":   timestamp,
		})
	if result.Error != nil {
		return false, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot mark bulk CSV recipient [%s] as failed", recipientID))
	}
	return result.RowsAffected > 0, nil
}

// RecoverStaleRecipients releases recipients whose worker lease expired.
func (r *gormBulkCSVRepository) RecoverStaleRecipients(ctx context.Context, staleBefore time.Time, maxAttempts uint, timestamp time.Time) ([]uuid.UUID, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	sendIDs := make([]uuid.UUID, 0)
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_send_recipients
		SET status = CASE WHEN attempts >= ? THEN ? ELSE ? END,
			last_error = CASE WHEN attempts >= ? THEN ? ELSE last_error END,
			locked_at = NULL,
			locked_by = '',
			updated_at = ?
		WHERE status = ? AND locked_at < ?
		RETURNING send_id`,
		maxAttempts,
		entities.BulkCSVRecipientStatusFailed,
		entities.BulkCSVRecipientStatusQueued,
		maxAttempts,
		"maximum submission attempts exceeded",
		timestamp,
		entities.BulkCSVRecipientStatusSubmitting,
		staleBefore,
	).Scan(&sendIDs).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot recover stale bulk CSV recipients"))
	}
	return sendIDs, nil
}

// RefreshSendCounts recomputes a send's progress counters from its recipients.
func (r *gormBulkCSVRepository) RefreshSendCounts(ctx context.Context, sendID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	var counts struct {
		Queued    int
		Scheduled int
		Failed    int
		Sent      int
		Delivered int
		Expired   int
		Cancelled int
	}
	err := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Select(`
			COUNT(*) FILTER (WHERE status IN ('queued', 'submitting')) AS queued,
			COUNT(*) FILTER (WHERE status IN ('scheduled', 'sending', 'sent', 'delivered')) AS scheduled,
			COUNT(*) FILTER (WHERE status IN ('failed', 'expired')) AS failed,
			COUNT(*) FILTER (WHERE status IN ('sent', 'delivered')) AS sent,
			COUNT(*) FILTER (WHERE status = 'delivered') AS delivered,
			COUNT(*) FILTER (WHERE status = 'expired') AS expired,
			COUNT(*) FILTER (WHERE status = 'cancelled') AS cancelled`).
		Where("send_id = ?", sendID).
		Scan(&counts).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot count recipients for bulk CSV send [%s]", sendID))
	}

	send := new(entities.BulkCSVSend)
	if err = r.db.WithContext(ctx).Where("id = ?", sendID).First(send).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV send [%s] not found", sendID))
		}
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load bulk CSV send [%s]", sendID))
	}

	send.Queued = counts.Queued
	send.Scheduled = counts.Scheduled
	send.Failed = counts.Failed
	send.Sent = counts.Sent
	send.Delivered = counts.Delivered
	send.Expired = counts.Expired
	send.Cancelled = counts.Cancelled

	// Remaining counts every recipient that has not been sent yet. failed and
	// expired are included because Resume re-queues them with a new generation.
	send.Remaining = counts.Queued + (counts.Scheduled - counts.Sent) + counts.Failed

	// sent+delivered is the only real delivery progress. Any increase resets the
	// failure streak the supervisor watches. Compare before overwriting the
	// previous value (send.Sent was the old sent+delivered count).
	progressed := counts.Sent > send.Sent
	if progressed {
		send.LastProgressAt = &timestamp
		send.ConsecutiveFailures = 0
	}

	// A send is in flight while any recipient is queued, scheduled or sending.
	// The old check only looked at queued and therefore declared a fully
	// scheduled batch complete while its messages were still on the handset.
	inFlight := counts.Queued + (counts.Scheduled - counts.Sent)
	switch {
	case send.Status == entities.BulkCSVSendStatusCancelled:
		// Cancelled is terminal. Messages that were already on the handset may
		// still report back after the cancel, so keep the status and completion
		// time instead of letting the counts rewrite them.
		if send.CompletedAt == nil {
			completedAt := timestamp
			send.CompletedAt = &completedAt
		}
	case send.Status == entities.BulkCSVSendStatusPaused && send.Remaining > 0:
		// Keep the pause and its completion time until the admin resumes.
		send.CompletedAt = nil
	case inFlight > 0:
		send.Status = entities.BulkCSVSendStatusSending
		send.CompletedAt = nil
	default:
		if send.CompletedAt == nil {
			completedAt := timestamp
			send.CompletedAt = &completedAt
		}
		switch {
		case counts.Scheduled > 0 && counts.Failed == 0:
			send.Status = entities.BulkCSVSendStatusCompleted
		case counts.Scheduled > 0:
			send.Status = entities.BulkCSVSendStatusPartial
		default:
			send.Status = entities.BulkCSVSendStatusFailed
		}
	}

	if err = r.UpdateSend(ctx, send); err != nil {
		return nil, err
	}
	return send, nil
}

// IndexRecipients lists recipients for one send.
func (r *gormBulkCSVRepository) IndexRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, status string, limit int, offset int) ([]entities.BulkCSVSendRecipient, int64, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	base := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("user_id = ? AND send_id = ?", userID, sendID)
	if status != "" {
		base = base.Where("status = ?", status)
	}

	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot count bulk CSV recipients for send [%s]", sendID))
	}

	recipients := make([]entities.BulkCSVSendRecipient, 0)
	if err := base.Order("position ASC").Limit(limit).Offset(offset).Find(&recipients).Error; err != nil {
		return nil, 0, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot list bulk CSV recipients for send [%s]", sendID))
	}
	return recipients, total, nil
}

// LoadRecipient loads one recipient.
func (r *gormBulkCSVRepository) LoadRecipient(ctx context.Context, userID entities.UserID, recipientID uuid.UUID) (*entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	recipient := new(entities.BulkCSVSendRecipient)
	err := r.db.WithContext(ctx).Where("user_id = ? AND id = ?", userID, recipientID).First(recipient).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeNotFound, "bulk CSV recipient [%s] not found", recipientID))
	}
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load bulk CSV recipient [%s]", recipientID))
	}
	return recipient, nil
}

// RetryRecipient requeues a terminal recipient with a new message generation.
func (r *gormBulkCSVRepository) RetryRecipient(ctx context.Context, userID entities.UserID, recipientID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("user_id = ? AND id = ?", userID, recipientID).
		Where("status IN ?", []string{
			entities.BulkCSVRecipientStatusFailed,
			entities.BulkCSVRecipientStatusExpired,
			entities.BulkCSVRecipientStatusCancelled,
		}).
		Updates(map[string]any{
			"status":       entities.BulkCSVRecipientStatusQueued,
			"generation":   gorm.Expr("generation + 1"),
			"attempts":     0,
			"message_id":   nil,
			"last_error":   "",
			"scheduled_at": timestamp,
			"locked_at":    nil,
			"locked_by":    "",
			"updated_at":   timestamp,
		})
	if result.Error != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot retry bulk CSV recipient [%s]", recipientID))
	}
	if result.RowsAffected == 0 {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeConflict, "bulk CSV recipient [%s] cannot be retried", recipientID))
	}
	return r.LoadRecipient(ctx, userID, recipientID)
}

// RetryFailedRecipients requeues every failed or expired recipient of a send
// with a fresh message generation. Recipients that are still queued, scheduled
// or were cancelled are left untouched, so a retry never resends a message that
// is still in flight and never resurrects a recipient the operator cancelled.
func (r *gormBulkCSVRepository) RetryFailedRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) ([]entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	recipients := make([]entities.BulkCSVSendRecipient, 0)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// A recipient may have replied STOP after the batch was created. Retire
		// those instead of retrying them, so a retry can never override the
		// opt-out list that the original send respected.
		if err := tx.Exec(`
			UPDATE bulk_csv_send_recipients AS r
			SET status = ?, last_error = ?, scheduled_at = NULL, locked_at = NULL, locked_by = '', updated_at = ?
			WHERE r.user_id = ? AND r.send_id = ? AND r.status IN (?, ?)
				AND EXISTS (
					SELECT 1 FROM bulk_opt_outs AS o
					WHERE o.user_id = r.user_id AND o.phone_number = r.phone_number
				)`,
			entities.BulkCSVRecipientStatusCancelled,
			"recipient opted out",
			timestamp,
			userID,
			sendID,
			entities.BulkCSVRecipientStatusFailed,
			entities.BulkCSVRecipientStatusExpired,
		).Error; err != nil {
			return err
		}

		return tx.Raw(`
			UPDATE bulk_csv_send_recipients
			SET status = ?, generation = generation + 1, attempts = 0, message_id = NULL,
				last_error = '', scheduled_at = ?, locked_at = NULL, locked_by = '', updated_at = ?
			WHERE user_id = ? AND send_id = ? AND status IN (?, ?)
			RETURNING *`,
			entities.BulkCSVRecipientStatusQueued,
			timestamp,
			timestamp,
			userID,
			sendID,
			entities.BulkCSVRecipientStatusFailed,
			entities.BulkCSVRecipientStatusExpired,
		).Scan(&recipients).Error
	})
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot retry failed recipients for send [%s]", sendID))
	}
	return recipients, nil
}

// CancelRecipient marks a recipient as cancelled.
func (r *gormBulkCSVRepository) CancelRecipient(ctx context.Context, userID entities.UserID, recipientID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("user_id = ? AND id = ?", userID, recipientID).
		Where("status IN ?", []string{
			entities.BulkCSVRecipientStatusQueued,
			entities.BulkCSVRecipientStatusSubmitting,
			entities.BulkCSVRecipientStatusScheduled,
			entities.BulkCSVRecipientStatusSending,
			entities.BulkCSVRecipientStatusFailed,
			entities.BulkCSVRecipientStatusExpired,
			entities.BulkCSVRecipientStatusCancelled,
		}).
		Updates(map[string]any{
			"status":       entities.BulkCSVRecipientStatusCancelled,
			"scheduled_at": nil,
			"locked_at":    nil,
			"locked_by":    "",
			"updated_at":   timestamp,
		})
	if result.Error != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot cancel bulk CSV recipient [%s]", recipientID))
	}
	if result.RowsAffected == 0 {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(ErrCodeConflict, "bulk CSV recipient [%s] cannot be cancelled", recipientID))
	}
	return r.LoadRecipient(ctx, userID, recipientID)
}

// UpdateRecipientByMessageID updates the recipient associated with a message.
func (r *gormBulkCSVRepository) UpdateRecipientByMessageID(ctx context.Context, userID entities.UserID, messageID uuid.UUID, status string, timestamp time.Time, lastError string) (*entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	var allowed []string
	switch status {
	case entities.BulkCSVRecipientStatusSending:
		allowed = []string{entities.BulkCSVRecipientStatusScheduled}
	case entities.BulkCSVRecipientStatusSent:
		allowed = []string{entities.BulkCSVRecipientStatusScheduled, entities.BulkCSVRecipientStatusSending}
	case entities.BulkCSVRecipientStatusDelivered:
		allowed = []string{entities.BulkCSVRecipientStatusScheduled, entities.BulkCSVRecipientStatusSending, entities.BulkCSVRecipientStatusSent}
	case entities.BulkCSVRecipientStatusFailed, entities.BulkCSVRecipientStatusExpired:
		allowed = []string{entities.BulkCSVRecipientStatusScheduled, entities.BulkCSVRecipientStatusSending}
	case entities.BulkCSVRecipientStatusCancelled:
		allowed = []string{
			entities.BulkCSVRecipientStatusQueued,
			entities.BulkCSVRecipientStatusSubmitting,
			entities.BulkCSVRecipientStatusScheduled,
			entities.BulkCSVRecipientStatusSending,
		}
	default:
		return nil, nil
	}

	updates := map[string]any{
		"status":     status,
		"updated_at": timestamp,
	}
	if status == entities.BulkCSVRecipientStatusSent || status == entities.BulkCSVRecipientStatusDelivered {
		updates["sent_at"] = timestamp
	}
	if lastError != "" {
		updates["last_error"] = lastError
	}
	if status == entities.BulkCSVRecipientStatusCancelled {
		updates["scheduled_at"] = nil
		updates["locked_at"] = nil
		updates["locked_by"] = ""
	}

	result := r.db.WithContext(ctx).Model(&entities.BulkCSVSendRecipient{}).
		Where("user_id = ? AND message_id = ?", userID, messageID).
		Where("status IN ?", allowed).
		Updates(updates)
	if result.Error != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(result.Error, "cannot update bulk CSV recipient for message [%s]", messageID))
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}

	recipient := new(entities.BulkCSVSendRecipient)
	if err := r.db.WithContext(ctx).Where("user_id = ? AND message_id = ?", userID, messageID).First(recipient).Error; err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load bulk CSV recipient for message [%s]", messageID))
	}
	return recipient, nil
}

// PauseSend atomically pauses an active send.
func (r *gormBulkCSVRepository) PauseSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID, reason string, timestamp time.Time) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	send := new(entities.BulkCSVSend)
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_sends
		SET status = ?, pause_reason = ?, paused_at = ?,
			paused_notified_at = NULL, completed_at = NULL, updated_at = ?
		WHERE id = ? AND user_id = ? AND status IN (?, ?)
		RETURNING *`,
		entities.BulkCSVSendStatusPaused,
		reason,
		timestamp,
		timestamp,
		sendID,
		userID,
		entities.BulkCSVSendStatusQueued,
		entities.BulkCSVSendStatusSending,
	).Scan(send).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot pause bulk CSV send [%s]", sendID))
	}
	if send.ID == uuid.Nil {
		return nil, nil
	}
	return send, nil
}

// ResumeSend atomically resumes a paused send.
func (r *gormBulkCSVRepository) ResumeSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	send := new(entities.BulkCSVSend)
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_sends
		SET status = ?, pause_reason = NULL, paused_at = NULL,
			paused_notified_at = NULL, completed_at = NULL,
			consecutive_failures = 0, last_progress_at = ?, updated_at = ?
		WHERE id = ? AND user_id = ? AND status = ?
		RETURNING *`,
		entities.BulkCSVSendStatusSending,
		timestamp,
		timestamp,
		sendID,
		userID,
		entities.BulkCSVSendStatusPaused,
	).Scan(send).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot resume bulk CSV send [%s]", sendID))
	}
	if send.ID == uuid.Nil {
		return nil, nil
	}
	return send, nil
}

// CancelSend atomically abandons a send that has not finished yet. A completed
// or failed batch is never rewritten as cancelled.
func (r *gormBulkCSVRepository) CancelSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) (*entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	send := new(entities.BulkCSVSend)
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_sends
		SET status = ?, pause_reason = NULL, paused_at = NULL,
			paused_notified_at = NULL, completed_at = ?, updated_at = ?
		WHERE id = ? AND user_id = ? AND status IN (?, ?, ?)
		RETURNING *`,
		entities.BulkCSVSendStatusCancelled,
		timestamp,
		timestamp,
		sendID,
		userID,
		entities.BulkCSVSendStatusPaused,
		entities.BulkCSVSendStatusQueued,
		entities.BulkCSVSendStatusSending,
	).Scan(send).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot cancel bulk CSV send [%s]", sendID))
	}
	if send.ID == uuid.Nil {
		return nil, nil
	}
	return send, nil
}

// CancelSendRecipients marks every recipient that has not been delivered yet as
// cancelled. Sent and delivered rows are left alone, because a message that
// already left the handset cannot be recalled. The cancelled rows are returned
// so the caller can cancel the messages that were already waiting on a phone.
func (r *gormBulkCSVRepository) CancelSendRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, timestamp time.Time) ([]entities.BulkCSVSendRecipient, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	recipients := make([]entities.BulkCSVSendRecipient, 0)
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_send_recipients
		SET status = ?, scheduled_at = NULL, locked_at = NULL,
			locked_by = '', updated_at = ?
		WHERE user_id = ? AND send_id = ?
		  AND status IN (?, ?, ?, ?, ?, ?)
		RETURNING *`,
		entities.BulkCSVRecipientStatusCancelled,
		timestamp,
		userID,
		sendID,
		entities.BulkCSVRecipientStatusQueued,
		entities.BulkCSVRecipientStatusSubmitting,
		entities.BulkCSVRecipientStatusScheduled,
		entities.BulkCSVRecipientStatusSending,
		entities.BulkCSVRecipientStatusFailed,
		entities.BulkCSVRecipientStatusExpired,
	).Scan(&recipients).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot cancel recipients for bulk CSV send [%s]", sendID))
	}
	return recipients, nil
}

// MarkSendProgress records a delivered/sent event and clears the failure streak.
func (r *gormBulkCSVRepository) MarkSendProgress(ctx context.Context, sendID uuid.UUID, timestamp time.Time) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Model(&entities.BulkCSVSend{}).
		Where("id = ?", sendID).
		Updates(map[string]any{
			"last_progress_at":     timestamp,
			"consecutive_failures": 0,
			"updated_at":           timestamp,
		}).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot mark progress for bulk CSV send [%s]", sendID))
	}
	return nil
}

// MarkSendFailure records one failed/expired recipient.
func (r *gormBulkCSVRepository) MarkSendFailure(ctx context.Context, sendID uuid.UUID, timestamp time.Time) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Model(&entities.BulkCSVSend{}).
		Where("id = ? AND status IN ?", sendID, []string{
			entities.BulkCSVSendStatusQueued,
			entities.BulkCSVSendStatusSending,
		}).
		Updates(map[string]any{
			"consecutive_failures": gorm.Expr("consecutive_failures + 1"),
			"updated_at":           timestamp,
		}).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot mark failure for bulk CSV send [%s]", sendID))
	}
	return nil
}

// StalledSends returns active sends that have made no delivery progress or have
// failed repeatedly.
func (r *gormBulkCSVRepository) StalledSends(ctx context.Context, idleBefore time.Time, failureStreak int, now time.Time, limit int) ([]entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	sends := make([]entities.BulkCSVSend, 0)
	err := r.db.WithContext(ctx).Raw(`
		SELECT s.*
		FROM bulk_csv_sends s
		WHERE s.status IN (?, ?)
		  AND (
			COALESCE(s.last_progress_at, s.created_at) < ?
			OR s.consecutive_failures >= ?
		  )
		  AND EXISTS (
			SELECT 1
			FROM bulk_csv_send_recipients r
			WHERE r.send_id = s.id
			  AND r.status IN (?, ?, ?, ?)
			  AND (r.send_at IS NULL OR r.send_at <= ?)
		  )
		ORDER BY COALESCE(s.last_progress_at, s.created_at) ASC
		LIMIT ?`,
		entities.BulkCSVSendStatusQueued,
		entities.BulkCSVSendStatusSending,
		idleBefore,
		failureStreak,
		entities.BulkCSVRecipientStatusQueued,
		entities.BulkCSVRecipientStatusSubmitting,
		entities.BulkCSVRecipientStatusScheduled,
		entities.BulkCSVRecipientStatusSending,
		now,
		limit,
	).Scan(&sends).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot find stalled bulk CSV sends"))
	}
	return sends, nil
}

// UnnotifiedPausedSends returns paused sends whose pause notification has not
// been delivered yet, so the supervisor can retry it.
func (r *gormBulkCSVRepository) UnnotifiedPausedSends(ctx context.Context, limit int) ([]entities.BulkCSVSend, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	sends := make([]entities.BulkCSVSend, 0)
	err := r.db.WithContext(ctx).
		Where("status = ? AND paused_notified_at IS NULL AND remaining > 0", entities.BulkCSVSendStatusPaused).
		Order("paused_at ASC NULLS FIRST").
		Limit(limit).
		Find(&sends).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot find unnotified paused bulk CSV sends"))
	}
	return sends, nil
}

// ClaimPauseNotification lets exactly one caller send the pause notification.
func (r *gormBulkCSVRepository) ClaimPauseNotification(ctx context.Context, sendID uuid.UUID, timestamp time.Time) (bool, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	var claimed uuid.UUID
	err := r.db.WithContext(ctx).Raw(`
		UPDATE bulk_csv_sends
		SET paused_notified_at = ?, updated_at = ?
		WHERE id = ? AND status = ? AND paused_notified_at IS NULL
		RETURNING id`,
		timestamp,
		timestamp,
		sendID,
		entities.BulkCSVSendStatusPaused,
	).Scan(&claimed).Error
	if err != nil {
		return false, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot claim pause notification for bulk CSV send [%s]", sendID))
	}
	return claimed != uuid.Nil, nil
}

// ClearPauseNotification releases the notification claim after a failed send.
func (r *gormBulkCSVRepository) ClearPauseNotification(ctx context.Context, sendID uuid.UUID) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Model(&entities.BulkCSVSend{}).
		Where("id = ? AND status = ?", sendID, entities.BulkCSVSendStatusPaused).
		Update("paused_notified_at", nil).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot clear pause notification for bulk CSV send [%s]", sendID))
	}
	return nil
}

// RespacePendingNotifications restores the per-phone rate limit after a resume.
// Notifications that were pending when the send was paused are moved back to a
// staggered schedule anchored on the existing queue tail.
func (r *gormBulkCSVRepository) RespacePendingNotifications(ctx context.Context, sendID uuid.UUID, timestamp time.Time) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Exec(`
		WITH anchor AS (
			SELECT pn2.phone_id, MAX(pn2.scheduled_at) AS tail
			FROM phone_notifications pn2
			WHERE pn2.status = 'pending'
			  AND NOT EXISTS (
				SELECT 1 FROM bulk_csv_send_recipients r2
				WHERE r2.send_id = ? AND r2.message_id = pn2.message_id::uuid
			  )
			GROUP BY pn2.phone_id
		),
		target AS (
			SELECT pn.id, pn.phone_id,
			       ROW_NUMBER() OVER (PARTITION BY pn.phone_id ORDER BY r.position) AS rn,
			       COALESCE(NULLIF(p.messages_per_minute, 0), 20) AS rate
			FROM phone_notifications pn
			JOIN bulk_csv_send_recipients r ON r.message_id = pn.message_id::uuid
			JOIN phones p ON p.id = pn.phone_id
			WHERE r.send_id = ?
			  AND r.status IN ('scheduled', 'sending')
			  AND pn.status = 'pending'
		)
		UPDATE phone_notifications pn
		SET scheduled_at = GREATEST(?, COALESCE(a.tail, ?))
		                 + ((t.rn - 1) * (60.0 / t.rate)) * interval '1 second',
		    updated_at = ?
		FROM target t
		LEFT JOIN anchor a ON a.phone_id = t.phone_id
		WHERE pn.id = t.id`,
		sendID,
		sendID,
		timestamp,
		timestamp,
		timestamp,
	).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot respace notifications for bulk CSV send [%s]", sendID))
	}
	return nil
}

// ListMessageRefs returns the messages of the recipients that are still in flight.
func (r *gormBulkCSVRepository) ListMessageRefs(ctx context.Context, sendID uuid.UUID) ([]BulkCSVMessageRef, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	refs := make([]BulkCSVMessageRef, 0)
	err := r.db.WithContext(ctx).Raw(`
		SELECT r.message_id AS message_id,
		       r.sender AS sender,
		       (m.last_attempted_at IS NULL) AS never_fetched
		FROM bulk_csv_send_recipients r
		JOIN messages m ON m.id = r.message_id
		WHERE r.send_id = ?
		  AND r.message_id IS NOT NULL
		  AND r.status IN (?, ?)`,
		sendID,
		entities.BulkCSVRecipientStatusScheduled,
		entities.BulkCSVRecipientStatusSending,
	).Scan(&refs).Error
	if err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot list message refs for bulk CSV send [%s]", sendID))
	}
	return refs, nil
}

func (r *gormBulkCSVRepository) UpsertOptOut(ctx context.Context, optOut *entities.BulkOptOut) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	var existing entities.BulkOptOut
	err := r.db.WithContext(ctx).
		Where("user_id = ?", optOut.UserID).
		Where("phone_number = ?", optOut.PhoneNumber).
		First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := r.db.WithContext(ctx).Create(optOut).Error; err != nil {
			return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot create opt-out for [%s]", optOut.PhoneNumber))
		}
		return nil
	}
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load opt-out for [%s]", optOut.PhoneNumber))
	}
	if err := r.db.WithContext(ctx).
		Model(&existing).
		Updates(map[string]any{"reason": optOut.Reason, "source": optOut.Source}).Error; err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot update opt-out for [%s]", optOut.PhoneNumber))
	}
	optOut.ID = existing.ID
	optOut.CreatedAt = existing.CreatedAt
	return nil
}

func (r *gormBulkCSVRepository) DeleteOptOut(ctx context.Context, userID entities.UserID, phoneNumber string) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Where("phone_number = ?", phoneNumber).
		Delete(&entities.BulkOptOut{}).Error
	if err != nil {
		return r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot delete opt-out for [%s]", phoneNumber))
	}
	return nil
}

func (r *gormBulkCSVRepository) IndexOptOuts(ctx context.Context, userID entities.UserID) ([]entities.BulkOptOut, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	optOuts := make([]entities.BulkOptOut, 0)
	if err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("created_at DESC").Find(&optOuts).Error; err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot index opt-outs for user [%s]", userID))
	}
	return optOuts, nil
}

func (r *gormBulkCSVRepository) OptOutSet(ctx context.Context, userID entities.UserID, phoneNumbers []string) (map[string]bool, error) {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	result := make(map[string]bool, len(phoneNumbers))
	if len(phoneNumbers) == 0 {
		return result, nil
	}
	optOuts := make([]entities.BulkOptOut, 0)
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Where("phone_number IN ?", phoneNumbers).
		Find(&optOuts).Error; err != nil {
		return nil, r.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load opt-outs for user [%s]", userID))
	}
	for _, optOut := range optOuts {
		result[optOut.PhoneNumber] = true
	}
	return result, nil
}

func replaceFileRowsTx(tx *gorm.DB, file *entities.BulkCSVFile, rows []*entities.BulkCSVRow, expectedRevision uint) error {
	result := tx.Model(&entities.BulkCSVFile{}).
		Where("id = ?", file.ID).
		Where("user_id = ?", file.UserID).
		Where("revision = ?", expectedRevision).
		Updates(map[string]any{
			"name":            file.Name,
			"default_sender":  file.DefaultSender,
			"default_content": file.DefaultContent,
			"status":          file.Status,
			"revision":        expectedRevision + 1,
			"row_count":       file.RowCount,
			"valid_count":     file.ValidCount,
			"invalid_count":   file.InvalidCount,
			"source_headers":  file.SourceHeaders,
			"warnings":        file.Warnings,
			"updated_at":      file.UpdatedAt,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return stacktrace.NewErrorWithCode(ErrCodeConflict, "bulk CSV file [%s] has been modified", file.ID)
	}
	if err := tx.Where("file_id = ?", file.ID).Delete(&entities.BulkCSVRecipientClaim{}).Error; err != nil {
		return err
	}
	if err := tx.Where("file_id = ?", file.ID).Delete(&entities.BulkCSVRow{}).Error; err != nil {
		return err
	}
	if len(rows) > 0 {
		if err := tx.CreateInBatches(rows, 200).Error; err != nil {
			return err
		}
	}
	return createRecipientClaimsTx(tx, file.UserID, file.ID, rows)
}

func createRecipientClaimsTx(tx *gorm.DB, userID entities.UserID, fileID uuid.UUID, rows []*entities.BulkCSVRow) error {
	claims := make([]entities.BulkCSVRecipientClaim, 0, len(rows))
	now := time.Now().UTC()
	for _, row := range rows {
		if row.PhoneNumber == "" {
			continue
		}
		claims = append(claims, entities.BulkCSVRecipientClaim{
			ID:          uuid.New(),
			UserID:      userID,
			PhoneNumber: row.PhoneNumber,
			FileID:      fileID,
			RowID:       row.ID,
			CreatedAt:   now,
		})
	}
	if len(claims) == 0 {
		return nil
	}
	if err := tx.CreateInBatches(claims, 200).Error; err != nil {
		if isDuplicateRecipientError(err) {
			return stacktrace.NewErrorWithCode(ErrCodeDuplicateRecipient, "recipient already exists in another saved CSV file")
		}
		return err
	}
	return nil
}

func isDuplicateRecipientError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "duplicate key") ||
		strings.Contains(message, "unique constraint") ||
		strings.Contains(message, "duplicated key")
}
