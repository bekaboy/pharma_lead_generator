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
	UpdateSend(ctx context.Context, send *entities.BulkCSVSend) error
	LoadSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*entities.BulkCSVSend, error)
	LoadSendByIdempotencyKey(ctx context.Context, userID entities.UserID, key string) (*entities.BulkCSVSend, error)
	IndexSends(ctx context.Context, userID entities.UserID, fileID uuid.UUID) ([]entities.BulkCSVSend, error)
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

func (r *gormBulkCSVRepository) UpdateSend(ctx context.Context, send *entities.BulkCSVSend) error {
	ctx, span := r.tracer.Start(ctx)
	defer span.End()

	err := r.db.WithContext(ctx).Model(&entities.BulkCSVSend{}).
		Where("id = ?", send.ID).
		Updates(map[string]any{
			"status":       send.Status,
			"queued":       send.Queued,
			"failed":       send.Failed,
			"scheduled":    send.Scheduled,
			"suppressed":   send.Suppressed,
			"completed_at": send.CompletedAt,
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
