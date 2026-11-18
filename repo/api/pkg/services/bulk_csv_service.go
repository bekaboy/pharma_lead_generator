package services

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/nyaruka/phonenumbers"
	"github.com/palantir/stacktrace"
)

const (
	BulkCSVMaxRows         = 1000
	BulkCSVMaxFileBytes    = 5_000_000
	BulkCSVMaxContentBytes = 1024
	BulkCSVMaxAttachments  = 10
	BulkCSVMaxSendHours    = 420
	BulkCSVMaxApplyFiles   = 50
	BulkCSVMaxAddRowCount  = 250
	BulkCSVMaxCheckNumbers = 5000
)

var bulkOptOutKeywords = map[string]struct{}{
	"stop":        {},
	"stopall":     {},
	"unsubscribe": {},
	"opt out":     {},
	"cancel":      {},
	"end":         {},
	"quit":        {},
	"remove":      {},
}

// BulkCSVService manages saved CSV batches, opt-outs, and server-side sends.
type BulkCSVService struct {
	logger         telemetry.Logger
	tracer         telemetry.Tracer
	repository     repositories.BulkCSVRepository
	phoneService   *PhoneService
	userService    *UserService
	messageService *MessageService
	metrics        *BulkCSVMetrics
	notifier       *BulkCSVNotifier
}

// NewBulkCSVService creates a new BulkCSVService.
func NewBulkCSVService(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	repository repositories.BulkCSVRepository,
	phoneService *PhoneService,
	userService *UserService,
	messageService *MessageService,
	metrics *BulkCSVMetrics,
	notifier *BulkCSVNotifier,
) *BulkCSVService {
	return &BulkCSVService{
		logger:         logger.WithService(fmt.Sprintf("%T", &BulkCSVService{})),
		tracer:         tracer,
		repository:     repository,
		phoneService:   phoneService,
		userService:    userService,
		messageService: messageService,
		metrics:        metrics,
		notifier:       notifier,
	}
}

// BulkCSVRowInput is a single editable row supplied by the dashboard.
type BulkCSVRowInput struct {
	PhoneNumber       string            `json:"phone_number"`
	Sender            string            `json:"sender"`
	ContentOverride   *string           `json:"content_override"`
	SendAt            *time.Time        `json:"send_at"`
	AttachmentURLs    []string          `json:"attachment_urls"`
	Extra             map[string]string `json:"extra"`
	IsNew             bool              `json:"is_new"`
	OriginalRowNumber *int              `json:"original_row_number"`
}

// BulkCSVUpdateParams is the full-document update payload.
type BulkCSVUpdateParams struct {
	Name           string
	DefaultSender  string
	DefaultContent string
	Revision       uint
	Rows           []BulkCSVRowInput
}

// BulkCSVSendParams controls a server-side batch send.
type BulkCSVSendParams struct {
	IdempotencyKey string
	Source         string
	Revision       uint
}

// BulkCSVSendResult is the outcome of a send request.
type BulkCSVSendResult struct {
	Send    *entities.BulkCSVSend `json:"send"`
	Created bool                  `json:"created"`
}

// BulkCSVRetryFailedResult reports a bulk retry of failed or expired recipients.
type BulkCSVRetryFailedResult struct {
	Send         *entities.BulkCSVSend `json:"send"`
	RetriedCount int                   `json:"retried_count"`
	TotalFailed  int                   `json:"total_failed"`
}

// BulkCSVApplyContentFile identifies one file to update in a bulk apply.
type BulkCSVApplyContentFile struct {
	FileID   uuid.UUID `json:"id"`
	Revision uint      `json:"revision"`
}

// BulkCSVApplyContentParams replaces the shared content of several saved files.
type BulkCSVApplyContentParams struct {
	Content        string                    `json:"content"`
	ClearOverrides bool                      `json:"clear_overrides"`
	Files          []BulkCSVApplyContentFile `json:"files"`
}

// BulkCSVApplyContentResult is the outcome of an all-or-nothing content apply.
type BulkCSVApplyContentResult struct {
	Files   []*entities.BulkCSVFile `json:"files"`
	Updated int                     `json:"updated"`
}

// BulkCSVSummary is the contact-library summary returned to the bot.
type BulkCSVSummary struct {
	Files               []entities.BulkCSVFileSummary `json:"files"`
	Total               int                           `json:"total"`
	TotalContacts       int                           `json:"total_contacts"`
	TotalUniqueContacts int64                         `json:"total_unique_contacts"`
	TotalInvalid        int                           `json:"total_invalid"`
}

// BulkCSVCheckParams is a list of contact numbers to look up.
type BulkCSVCheckParams struct {
	PhoneNumbers []string `json:"phone_numbers"`
}

// BulkCSVInvalidNumber explains why one input could not be normalized.
type BulkCSVInvalidNumber struct {
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

// BulkCSVContactPresent lists the files that contain one contact.
type BulkCSVContactPresent struct {
	PhoneNumber string                            `json:"phone_number"`
	Files       []entities.BulkCSVContactLocation `json:"files"`
}

// BulkCSVCheckResult reports which contacts are already present.
type BulkCSVCheckResult struct {
	InputCount          int                     `json:"input_count"`
	ValidCount          int                     `json:"valid_count"`
	InvalidCount        int                     `json:"invalid_count"`
	DuplicateInputCount int                     `json:"duplicate_input_count"`
	Present             []BulkCSVContactPresent `json:"present"`
	Missing             []string                `json:"missing"`
	Invalid             []BulkCSVInvalidNumber  `json:"invalid"`
}

// BulkCSVAddRowsParams appends several recipients to one saved file.
type BulkCSVAddRowsParams struct {
	PhoneNumbers []string `json:"phone_numbers"`
	Revision     uint     `json:"revision"`
	MaxRows      int      `json:"max_rows"`
}

// BulkCSVAddRowsResult is the outcome of a bulk append.
type BulkCSVAddRowsResult struct {
	File       *entities.BulkCSVFile `json:"file"`
	AddedCount int                   `json:"added_count"`
}

// BulkCSVAddRowParams adds one recipient to an existing saved file.
type BulkCSVAddRowParams struct {
	PhoneNumber string `json:"phone_number"`
	Sender      string `json:"sender"`
	Revision    uint   `json:"revision"`
}

// BulkCSVAddRowResult is the outcome of adding one recipient.
type BulkCSVAddRowResult struct {
	File *entities.BulkCSVFile `json:"file"`
	Row  *entities.BulkCSVRow  `json:"row"`
}

type parsedCSVRow struct {
	phoneNumber       string
	sender            string
	content           string
	sendTime          string
	attachmentURLs    string
	extra             map[string]string
	originalRowNumber int
}

// Import parses and stores a CSV file.
func (s *BulkCSVService) Import(
	ctx context.Context,
	userID entities.UserID,
	filename string,
	content []byte,
	name string,
	defaultSender string,
	defaultContent string,
) (*entities.BulkCSVFile, []string, url.Values, error) {
	ctx, span, ctxLogger := s.tracer.StartWithLogger(ctx, s.logger)
	defer span.End()

	user, err := s.userService.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load user [%s]", userID))
	}

	validationErrors := url.Values{}
	if len(content) >= BulkCSVMaxFileBytes {
		validationErrors.Add("document", fmt.Sprintf("The CSV file must be less than %s bytes.", formatInt(BulkCSVMaxFileBytes)))
		return nil, nil, validationErrors, nil
	}
	if strings.TrimSpace(filename) == "" {
		filename = "upload.csv"
	}
	if strings.TrimSpace(name) == "" {
		name = strings.TrimSuffix(filename, ".csv")
	}

	headers, parsedRows, err := parseBulkCSV(content)
	if err != nil {
		validationErrors.Add("document", err.Error())
		return nil, nil, validationErrors, nil
	}
	if len(parsedRows) == 0 {
		validationErrors.Add("document", "The uploaded file does not contain any recipient rows.")
		return nil, nil, validationErrors, nil
	}
	if len(parsedRows) > BulkCSVMaxRows {
		validationErrors.Add("document", fmt.Sprintf("The CSV file must contain at most %d rows.", BulkCSVMaxRows))
		return nil, nil, validationErrors, nil
	}

	defaultSender = strings.TrimSpace(defaultSender)
	defaultContent = strings.TrimSpace(defaultContent)
	if defaultContent == "" {
		defaultContent = commonContent(parsedRows)
	}

	now := time.Now().UTC()
	file := &entities.BulkCSVFile{
		ID:               uuid.New(),
		UserID:           userID,
		Name:             strings.TrimSpace(name),
		OriginalFilename: filename,
		DefaultSender:    defaultSender,
		DefaultContent:   defaultContent,
		Status:           entities.BulkCSVStatusDraft,
		Revision:         1,
		SourceHeaders:    pq.StringArray(headers),
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	rows := make([]*entities.BulkCSVRow, 0, len(parsedRows))
	for index, parsed := range parsedRows {
		sender := strings.TrimSpace(parsed.sender)
		if sender == "" {
			sender = defaultSender
		}
		var override *string
		if strings.TrimSpace(parsed.content) != "" && parsed.content != defaultContent {
			value := parsed.content
			override = &value
		}
		rows = append(rows, newBulkCSVRow(file.ID, index, parsed, sender, override, user.Location()))
	}
	if file.DefaultSender == "" && len(rows) > 0 {
		file.DefaultSender = rows[0].Sender
	}

	warnings, err := s.validateRows(ctx, userID, file, rows)
	if err != nil {
		return nil, nil, nil, err
	}
	file.Warnings = pq.StringArray(warnings)
	setBulkCSVCounts(file, rows)

	if conflicts := recipientConflictMessages(rows); len(conflicts) > 0 {
		validationErrors.Add("rows", strings.Join(conflicts, " "))
		return nil, nil, validationErrors, nil
	}

	if err := s.repository.CreateFile(ctx, file, rows); err != nil {
		return nil, nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot store imported CSV file"))
	}

	file.Rows = dereferenceRows(rows)
	ctxLogger.Info(fmt.Sprintf("imported CSV file [%s] with [%d] rows for user [%s]", file.ID, len(rows), userID))
	return file, warnings, nil, nil
}

// Index lists the user's saved CSV files.
func (s *BulkCSVService) Index(ctx context.Context, userID entities.UserID, limit int, offset int) ([]entities.BulkCSVFile, int64, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	files, total, err := s.repository.IndexFiles(ctx, userID, limit, offset)
	if err != nil {
		return nil, 0, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot list CSV files"))
	}
	s.attachActiveSends(ctx, userID, files)
	return files, total, nil
}

// attachActiveSends populates the transient active_send field on a file list.
func (s *BulkCSVService) attachActiveSends(ctx context.Context, userID entities.UserID, files []entities.BulkCSVFile) {
	if len(files) == 0 {
		return
	}
	fileIDs := make([]uuid.UUID, 0, len(files))
	for index := range files {
		fileIDs = append(fileIDs, files[index].ID)
	}
	active, err := s.repository.ActiveSendsByFileIDs(ctx, userID, fileIDs)
	if err != nil {
		s.logger.Error(stacktrace.Propagate(err, "cannot load active sends for CSV files"))
		return
	}
	for index := range files {
		if send, ok := active[files[index].ID]; ok {
			files[index].ActiveSend = send
		}
	}
}

// Load returns one saved CSV file.
func (s *BulkCSVService) Load(ctx context.Context, userID entities.UserID, fileID uuid.UUID) (*entities.BulkCSVFile, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	file, err := s.repository.LoadFile(ctx, userID, fileID, true)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}
	return file, nil
}

// Update replaces a saved file's editable fields and rows.
func (s *BulkCSVService) Update(ctx context.Context, userID entities.UserID, fileID uuid.UUID, params BulkCSVUpdateParams) (*entities.BulkCSVFile, url.Values, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	user, err := s.userService.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load user [%s]", userID))
	}

	file, err := s.repository.LoadFile(ctx, userID, fileID, false)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}

	validationErrors := url.Values{}
	if params.Revision == 0 {
		validationErrors.Add("revision", "The revision field is required.")
		return nil, validationErrors, nil
	}
	if params.Revision != file.Revision {
		return nil, nil, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "CSV file [%s] has been modified", fileID)
	}
	if strings.TrimSpace(params.Name) == "" {
		validationErrors.Add("name", "The name field is required.")
	}
	if len(params.Rows) == 0 {
		validationErrors.Add("rows", "Add at least one recipient.")
	}
	if len(params.Rows) > BulkCSVMaxRows {
		validationErrors.Add("rows", fmt.Sprintf("A file can contain at most %d recipients.", BulkCSVMaxRows))
	}
	if len(validationErrors) > 0 {
		return nil, validationErrors, nil
	}

	now := time.Now().UTC()
	file.Name = strings.TrimSpace(params.Name)
	file.DefaultSender = strings.TrimSpace(params.DefaultSender)
	file.DefaultContent = strings.TrimSpace(params.DefaultContent)
	file.Status = entities.BulkCSVStatusDraft
	file.UpdatedAt = now

	rows := make([]*entities.BulkCSVRow, 0, len(params.Rows))
	for index, input := range params.Rows {
		parsed := parsedCSVRow{
			phoneNumber:       input.PhoneNumber,
			sender:            input.Sender,
			extra:             input.Extra,
			originalRowNumber: index + 1,
		}
		if input.OriginalRowNumber != nil {
			parsed.originalRowNumber = *input.OriginalRowNumber
		}
		row := newBulkCSVRow(file.ID, index, parsed, strings.TrimSpace(input.Sender), input.ContentOverride, user.Location())
		row.SendAt = input.SendAt
		row.AttachmentURLs = pq.StringArray(cleanStrings(input.AttachmentURLs))
		row.IsNew = input.IsNew
		if row.Sender == "" {
			row.Sender = file.DefaultSender
		}
		rows = append(rows, row)
	}

	warnings, err := s.validateRows(ctx, userID, file, rows)
	if err != nil {
		return nil, nil, err
	}
	file.Warnings = pq.StringArray(warnings)
	setBulkCSVCounts(file, rows)

	if conflicts := recipientConflictMessages(rows); len(conflicts) > 0 {
		validationErrors.Add("rows", strings.Join(conflicts, " "))
		return nil, validationErrors, nil
	}

	if err := s.repository.UpdateFile(ctx, file, rows, params.Revision); err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot update CSV file [%s]", fileID))
	}
	file.Revision++
	file.Rows = dereferenceRows(rows)
	return file, nil, nil
}

// ApplyContent replaces the shared message content of several files atomically.
func (s *BulkCSVService) ApplyContent(ctx context.Context, userID entities.UserID, params BulkCSVApplyContentParams) (*BulkCSVApplyContentResult, url.Values, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	validationErrors := url.Values{}
	content := strings.TrimSpace(params.Content)
	if content == "" {
		validationErrors.Add("content", "The message content is required.")
	} else if len([]byte(content)) > BulkCSVMaxContentBytes {
		validationErrors.Add("content", fmt.Sprintf("The message content must be at most %d bytes.", BulkCSVMaxContentBytes))
	}
	if len(params.Files) == 0 {
		validationErrors.Add("files", "Select at least one CSV file.")
	}
	if len(params.Files) > BulkCSVMaxApplyFiles {
		validationErrors.Add("files", fmt.Sprintf("Select at most %d CSV files at a time.", BulkCSVMaxApplyFiles))
	}
	seen := make(map[uuid.UUID]bool, len(params.Files))
	for _, item := range params.Files {
		if item.FileID == uuid.Nil {
			validationErrors.Add("files", "Each selected CSV file must have a valid id.")
			continue
		}
		if seen[item.FileID] {
			validationErrors.Add("files", "The same CSV file was selected more than once.")
		}
		seen[item.FileID] = true
		if item.Revision == 0 {
			validationErrors.Add("files", "Each selected CSV file must include its revision.")
		}
	}
	if len(validationErrors) > 0 {
		return nil, validationErrors, nil
	}

	now := time.Now().UTC()
	repoFiles := make([]repositories.BulkCSVContentFile, 0, len(params.Files))
	resultFiles := make([]*entities.BulkCSVFile, 0, len(params.Files))
	for _, item := range params.Files {
		file, loadErr := s.repository.LoadFile(ctx, userID, item.FileID, true)
		if loadErr != nil {
			return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(loadErr, "cannot load CSV file [%s]", item.FileID))
		}
		if item.Revision != file.Revision {
			return nil, nil, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "CSV file [%s] has been modified", item.FileID)
		}

		file.DefaultContent = content
		file.Status = entities.BulkCSVStatusDraft
		file.UpdatedAt = now
		rows := make([]*entities.BulkCSVRow, 0, len(file.Rows))
		for index := range file.Rows {
			row := file.Rows[index]
			if params.ClearOverrides {
				row.ContentOverride = nil
			}
			rows = append(rows, &row)
		}
		warnings, validateErr := s.validateRows(ctx, userID, file, rows)
		if validateErr != nil {
			return nil, nil, validateErr
		}
		file.Warnings = pq.StringArray(warnings)
		setBulkCSVCounts(file, rows)
		if conflicts := recipientConflictMessages(rows); len(conflicts) > 0 {
			validationErrors.Add("rows", strings.Join(conflicts, " "))
			return nil, validationErrors, nil
		}
		file.Rows = dereferenceRows(rows)
		repoFiles = append(repoFiles, repositories.BulkCSVContentFile{
			File:             file,
			Rows:             rows,
			ExpectedRevision: item.Revision,
		})
		resultFiles = append(resultFiles, file)
	}

	if err := s.repository.ApplyContentToFiles(ctx, userID, repoFiles); err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot apply content to CSV files"))
	}
	for _, file := range resultFiles {
		file.Revision++
	}
	return &BulkCSVApplyContentResult{Files: resultFiles, Updated: len(resultFiles)}, nil, nil
}

// Summary returns the user's contact library with per-file counts.
func (s *BulkCSVService) Summary(ctx context.Context, userID entities.UserID) (*BulkCSVSummary, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	files, totalUnique, err := s.repository.SummarizeFiles(ctx, userID)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot summarize CSV files"))
	}
	result := &BulkCSVSummary{
		Files:               files,
		Total:               len(files),
		TotalUniqueContacts: totalUnique,
	}
	for index := range result.Files {
		file := &result.Files[index]
		file.DuplicateCount = file.RowCount - file.UniqueCount
		file.HasContent = strings.TrimSpace(file.DefaultContent) != "" || file.ContentOverrideCount > 0
		file.ContactColumn, file.ContentColumn = summaryColumns(file.SourceHeaders)
		file.ContentPreview = previewText(file.DefaultContent, 200)
		result.TotalContacts += file.RowCount
		result.TotalInvalid += file.InvalidCount
	}
	return result, nil
}

// CheckContacts reports which normalized numbers already exist in the library.
func (s *BulkCSVService) CheckContacts(ctx context.Context, userID entities.UserID, params BulkCSVCheckParams) (*BulkCSVCheckResult, url.Values, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	validationErrors := url.Values{}
	if len(params.PhoneNumbers) == 0 {
		validationErrors.Add("phone_numbers", "Enter at least one phone number.")
		return nil, validationErrors, nil
	}
	if len(params.PhoneNumbers) > BulkCSVMaxCheckNumbers {
		validationErrors.Add("phone_numbers", fmt.Sprintf("Check at most %d phone numbers at a time.", BulkCSVMaxCheckNumbers))
		return nil, validationErrors, nil
	}

	unique, invalid, duplicates := normalizeContactInputs(params.PhoneNumbers)
	result := &BulkCSVCheckResult{
		InputCount:          len(params.PhoneNumbers),
		ValidCount:          len(unique),
		InvalidCount:        len(invalid),
		DuplicateInputCount: duplicates,
		Present:             make([]BulkCSVContactPresent, 0),
		Missing:             make([]string, 0),
		Invalid:             invalid,
	}
	locations, err := s.repository.ContactLocations(ctx, userID, unique)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot look up contact locations"))
	}
	for _, number := range unique {
		files := locations[number]
		if len(files) == 0 {
			result.Missing = append(result.Missing, number)
			continue
		}
		result.Present = append(result.Present, BulkCSVContactPresent{PhoneNumber: number, Files: files})
	}
	return result, nil, nil
}

// AddRows appends contacts to a saved file without revalidating existing invalid rows.
func (s *BulkCSVService) AddRows(ctx context.Context, userID entities.UserID, fileID uuid.UUID, params BulkCSVAddRowsParams) (*BulkCSVAddRowsResult, url.Values, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	validationErrors := url.Values{}
	if len(params.PhoneNumbers) == 0 {
		validationErrors.Add("phone_numbers", "Add at least one phone number.")
		return nil, validationErrors, nil
	}
	if len(params.PhoneNumbers) > BulkCSVMaxAddRowCount {
		validationErrors.Add("phone_numbers", fmt.Sprintf("Add at most %d phone numbers at a time.", BulkCSVMaxAddRowCount))
		return nil, validationErrors, nil
	}
	maxRows := params.MaxRows
	if maxRows == 0 {
		maxRows = BulkCSVMaxRows
	}
	if maxRows < 1 || maxRows > BulkCSVMaxRows {
		validationErrors.Add("max_rows", fmt.Sprintf("max_rows must be between 1 and %d.", BulkCSVMaxRows))
		return nil, validationErrors, nil
	}

	unique, invalid, duplicates := normalizeContactInputs(params.PhoneNumbers)
	if len(invalid) > 0 {
		for _, item := range invalid {
			validationErrors.Add("phone_numbers", fmt.Sprintf("%s: %s", item.Value, item.Reason))
		}
		return nil, validationErrors, nil
	}
	if duplicates > 0 {
		validationErrors.Add("phone_numbers", "Remove duplicate phone numbers before adding contacts.")
		return nil, validationErrors, nil
	}

	user, err := s.userService.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load user [%s]", userID))
	}
	file, err := s.repository.LoadFile(ctx, userID, fileID, true)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}
	if params.Revision == 0 {
		validationErrors.Add("revision", "The revision field is required.")
		return nil, validationErrors, nil
	}
	if params.Revision != file.Revision {
		return nil, nil, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "CSV file [%s] has been modified", fileID)
	}
	if strings.TrimSpace(file.DefaultSender) == "" {
		validationErrors.Add("rows", "This CSV file needs a sender before contacts can be added.")
	}
	if strings.TrimSpace(file.DefaultContent) == "" {
		validationErrors.Add("rows", "This CSV file needs message content before contacts can be added.")
	}
	if len(file.Rows)+len(unique) > maxRows {
		validationErrors.Add("rows", fmt.Sprintf("Adding these contacts would exceed the %d-row limit.", maxRows))
	}
	if len(validationErrors) > 0 {
		return nil, validationErrors, nil
	}

	now := time.Now().UTC()
	rows := make([]*entities.BulkCSVRow, 0, len(file.Rows)+len(unique))
	originalErrors := make([]string, len(file.Rows))
	for index := range file.Rows {
		existing := file.Rows[index]
		originalErrors[index] = existing.ValidationError
		rows = append(rows, &existing)
	}
	newRows := make([]*entities.BulkCSVRow, 0, len(unique))
	for index, number := range unique {
		row := newBulkCSVRow(file.ID, len(file.Rows)+index, parsedCSVRow{
			phoneNumber:       number,
			sender:            file.DefaultSender,
			originalRowNumber: len(file.Rows) + index + 1,
		}, file.DefaultSender, nil, user.Location())
		row.IsNew = true
		rows = append(rows, row)
		newRows = append(newRows, row)
	}

	warnings, err := s.validateRows(ctx, userID, file, rows)
	if err != nil {
		return nil, nil, err
	}
	for index := range file.Rows {
		rows[index].ValidationError = originalErrors[index]
	}

	rowErrors := url.Values{}
	for _, row := range newRows {
		if row.ValidationError != "" {
			rowErrors.Add("rows", fmt.Sprintf("Row %d: %s", row.Position+1, row.ValidationError))
		}
	}
	if len(rowErrors) == 0 {
		for _, message := range recipientConflictMessages(newRows) {
			rowErrors.Add("rows", message)
		}
	}
	if len(rowErrors) > 0 {
		return nil, rowErrors, nil
	}

	file.UpdatedAt = now
	file.Warnings = pq.StringArray(warnings)
	setBulkCSVCounts(file, rows)
	file.Status = entities.BulkCSVStatusDraft
	if err = s.repository.UpdateFile(ctx, file, rows, params.Revision); err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot append contacts to CSV file [%s]", fileID))
	}
	file.Revision++
	file.Rows = nil
	return &BulkCSVAddRowsResult{File: file, AddedCount: len(newRows)}, nil, nil
}

// AddRow appends one recipient to an existing saved file.
func (s *BulkCSVService) AddRow(ctx context.Context, userID entities.UserID, fileID uuid.UUID, params BulkCSVAddRowParams) (*BulkCSVAddRowResult, url.Values, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	user, err := s.userService.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load user [%s]", userID))
	}
	file, err := s.repository.LoadFile(ctx, userID, fileID, true)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}

	validationErrors := url.Values{}
	if params.Revision == 0 {
		validationErrors.Add("revision", "The revision field is required.")
		return nil, validationErrors, nil
	}
	if params.Revision != file.Revision {
		return nil, nil, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "CSV file [%s] has been modified", fileID)
	}
	if len(file.Rows) >= BulkCSVMaxAddRowCount {
		validationErrors.Add("rows", fmt.Sprintf("This CSV already has %d recipients. Upload another CSV before adding more.", BulkCSVMaxAddRowCount))
		return nil, validationErrors, nil
	}

	sender := strings.TrimSpace(params.Sender)
	if sender == "" {
		sender = file.DefaultSender
	}
	if sender == "" {
		phones, phoneErr := s.phoneService.Index(ctx, entities.AuthContext{ID: userID, Email: user.Email}, repositories.IndexParams{Limit: 100})
		if phoneErr != nil {
			return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(phoneErr, "cannot load phones for user [%s]", userID))
		}
		if user.ActivePhoneID != nil {
			for index := range *phones {
				if (*phones)[index].ID == *user.ActivePhoneID {
					sender = (*phones)[index].PhoneNumber
					break
				}
			}
		}
		if sender == "" && len(*phones) > 0 {
			sender = (*phones)[0].PhoneNumber
		}
	}
	parsed := parsedCSVRow{
		phoneNumber:       params.PhoneNumber,
		sender:            sender,
		originalRowNumber: len(file.Rows) + 1,
	}
	row := newBulkCSVRow(file.ID, len(file.Rows), parsed, sender, nil, user.Location())
	row.IsNew = true

	rows := make([]*entities.BulkCSVRow, 0, len(file.Rows)+1)
	for index := range file.Rows {
		existing := file.Rows[index]
		rows = append(rows, &existing)
	}
	rows = append(rows, row)
	warnings, err := s.validateRows(ctx, userID, file, rows)
	if err != nil {
		return nil, nil, err
	}
	if row.ValidationError != "" {
		validationErrors.Add("rows", row.ValidationError)
		return nil, validationErrors, nil
	}
	if conflicts := recipientConflictMessages(rows); len(conflicts) > 0 {
		validationErrors.Add("rows", strings.Join(conflicts, " "))
		return nil, validationErrors, nil
	}

	file.Warnings = pq.StringArray(warnings)
	file.UpdatedAt = time.Now().UTC()
	setBulkCSVCounts(file, rows)
	if err = s.repository.UpdateFile(ctx, file, rows, params.Revision); err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot add recipient to CSV file [%s]", fileID))
	}
	file.Revision++
	file.Rows = dereferenceRows(rows)
	return &BulkCSVAddRowResult{File: file, Row: row}, nil, nil
}

// Delete soft-deletes a saved CSV file.
func (s *BulkCSVService) Delete(ctx context.Context, userID entities.UserID, fileID uuid.UUID) error {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	if err := s.repository.DeleteFile(ctx, userID, fileID); err != nil {
		return s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot delete CSV file [%s]", fileID))
	}
	return nil
}

// Duplicate is disabled because recipient phone numbers are unique across saved files.
func (s *BulkCSVService) Duplicate(ctx context.Context, userID entities.UserID, fileID uuid.UUID) (*entities.BulkCSVFile, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	_ = ctx
	return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeDuplicateRecipient, "duplicating a CSV file would create duplicate recipients"))
}

// Export renders a saved file as an httpSMS-compatible CSV document.
func (s *BulkCSVService) Export(ctx context.Context, userID entities.UserID, fileID uuid.UUID) ([]byte, string, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	file, err := s.repository.LoadFile(ctx, userID, fileID, true)
	if err != nil {
		return nil, "", s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}

	buffer := new(bytes.Buffer)
	writer := csv.NewWriter(buffer)
	if err := writer.Write([]string{"FromPhoneNumber", "ToPhoneNumber", "Content", "SendTime(optional)", "AttachmentURLs(optional)"}); err != nil {
		return nil, "", s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot write CSV header"))
	}
	for _, row := range file.Rows {
		content := effectiveContent(file, &row)
		sendAt := ""
		if row.SendAt != nil {
			sendAt = row.SendAt.UTC().Format(time.RFC3339)
		}
		if err := writer.Write([]string{
			row.Sender,
			row.PhoneNumber,
			content,
			sendAt,
			strings.Join(row.AttachmentURLs, ","),
		}); err != nil {
			return nil, "", s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot write CSV row"))
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, "", s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot flush CSV"))
	}

	name := strings.TrimSuffix(file.OriginalFilename, ".csv")
	if name == "" {
		name = "bulk"
	}
	return buffer.Bytes(), name + "-export.csv", nil
}

// BulkCSVPreflight summarizes what will happen when a file is sent.
type BulkCSVPreflight struct {
	Total                  int      `json:"total"`
	Unique                 int      `json:"unique"`
	Invalid                int      `json:"invalid"`
	Duplicate              int      `json:"duplicate"`
	Suppressed             int      `json:"suppressed"`
	New                    int      `json:"new"`
	SuppressedPhoneNumbers []string `json:"suppressed_phone_numbers"`
}

// BulkRecipientGuard reports which recipients the legacy bulk upload path must
// not send to.
type BulkRecipientGuard struct {
	// Suppressed lists opted-out recipients, which are skipped silently.
	Suppressed []string `json:"suppressed"`
	// Claimed maps a phone number to the saved file that owns it. A claimed
	// number cannot be sent from the legacy path because it belongs to a
	// saved batch.
	Claimed map[string]string `json:"claimed"`
}

// GuardLegacyRecipients checks opt-outs and saved-file ownership for the
// legacy bulk upload path.
func (s *BulkCSVService) GuardLegacyRecipients(ctx context.Context, userID entities.UserID, phoneNumbers []string) (*BulkRecipientGuard, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	guard := &BulkRecipientGuard{
		Suppressed: make([]string, 0),
		Claimed:    make(map[string]string),
	}

	unique := make([]string, 0, len(phoneNumbers))
	seen := make(map[string]bool, len(phoneNumbers))
	for _, number := range phoneNumbers {
		number = strings.TrimSpace(number)
		if number == "" || seen[number] {
			continue
		}
		seen[number] = true
		unique = append(unique, number)
	}
	if len(unique) == 0 {
		return guard, nil
	}

	optOuts, err := s.repository.OptOutSet(ctx, userID, unique)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load opt-outs"))
	}
	for _, number := range unique {
		if optOuts[number] {
			guard.Suppressed = append(guard.Suppressed, number)
		}
	}

	owners, err := s.repository.RecipientOwners(ctx, userID, unique, uuid.Nil)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load recipient owners"))
	}
	guard.Claimed = owners
	return guard, nil
}

// Preflight validates a saved file without sending it.
func (s *BulkCSVService) Preflight(ctx context.Context, userID entities.UserID, fileID uuid.UUID) (*BulkCSVPreflight, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	file, err := s.repository.LoadFile(ctx, userID, fileID, true)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}
	if err = s.repository.VerifyFileClaims(ctx, userID, fileID); err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot verify recipient ownership for CSV file [%s]", fileID))
	}

	rows := make([]*entities.BulkCSVRow, 0, len(file.Rows))
	for index := range file.Rows {
		row := file.Rows[index]
		rows = append(rows, &row)
	}
	if _, err = s.validateRows(ctx, userID, file, rows); err != nil {
		return nil, err
	}

	preflight := &BulkCSVPreflight{
		Total:                  len(rows),
		SuppressedPhoneNumbers: make([]string, 0),
	}
	seen := make(map[string]bool, len(rows))
	numbers := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.ValidationError != "" {
			preflight.Invalid++
		}
		if row.IsNew {
			preflight.New++
		}
		if row.PhoneNumber == "" {
			continue
		}
		if seen[row.PhoneNumber] {
			preflight.Duplicate++
			continue
		}
		seen[row.PhoneNumber] = true
		preflight.Unique++
		numbers = append(numbers, row.PhoneNumber)
	}

	optOuts, err := s.repository.OptOutSet(ctx, userID, numbers)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load opt-outs"))
	}
	for _, number := range numbers {
		if optOuts[number] {
			preflight.Suppressed++
			preflight.SuppressedPhoneNumbers = append(preflight.SuppressedPhoneNumbers, number)
		}
	}
	return preflight, nil
}

// Send queues every valid, unsuppressed row of a saved CSV file.
func (s *BulkCSVService) Send(ctx context.Context, userID entities.UserID, fileID uuid.UUID, params BulkCSVSendParams) (*BulkCSVSendResult, url.Values, error) {
	ctx, span, ctxLogger := s.tracer.StartWithLogger(ctx, s.logger)
	defer span.End()

	if strings.TrimSpace(params.IdempotencyKey) == "" {
		return nil, url.Values{"idempotency_key": {"The Idempotency-Key header is required."}}, nil
	}

	existing, err := s.repository.LoadSendByIdempotencyKey(ctx, userID, params.IdempotencyKey)
	if err == nil {
		return &BulkCSVSendResult{Send: existing, Created: false}, nil, nil
	}
	if stacktrace.GetCode(err) != repositories.ErrCodeNotFound {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot check idempotency key"))
	}

	// One active send per file. This is what prevents the same CSV from being
	// queued multiple times while a previous send is still running. The partial
	// unique index ux_bulk_csv_sends_active_file is the race backstop.
	active, err := s.repository.LoadActiveSendForFile(ctx, userID, fileID)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot check active send for CSV file [%s]", fileID))
	}
	if active != nil {
		return nil, nil, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"CSV file [%s] already has an active send [%s]", fileID, active.ID,
		)
	}

	file, err := s.repository.LoadFile(ctx, userID, fileID, true)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load CSV file [%s]", fileID))
	}
	if len(file.Rows) == 0 {
		return nil, url.Values{"rows": {"This file does not contain any recipients."}}, nil
	}
	if params.Revision != 0 && params.Revision != file.Revision {
		return nil, nil, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "CSV file [%s] has been modified", fileID)
	}
	if err = s.repository.VerifyFileClaims(ctx, userID, fileID); err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot verify recipient ownership for CSV file [%s]", fileID))
	}

	rows := make([]*entities.BulkCSVRow, 0, len(file.Rows))
	for index := range file.Rows {
		row := file.Rows[index]
		rows = append(rows, &row)
	}
	_, err = s.validateRows(ctx, userID, file, rows)
	if err != nil {
		return nil, nil, err
	}

	rowErrors := url.Values{}
	validRows := make([]*entities.BulkCSVRow, 0, len(rows))
	for _, row := range rows {
		if row.ValidationError != "" {
			rowErrors.Add("rows", fmt.Sprintf("Row %d: %s", row.Position+1, row.ValidationError))
			continue
		}
		validRows = append(validRows, row)
	}
	if len(rowErrors) > 0 {
		return nil, rowErrors, nil
	}

	phoneNumbers := make([]string, 0, len(validRows))
	for _, row := range validRows {
		phoneNumbers = append(phoneNumbers, row.PhoneNumber)
	}
	optOuts, err := s.repository.OptOutSet(ctx, userID, phoneNumbers)
	if err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load opt-outs"))
	}

	now := time.Now().UTC()
	snapshot := make([]entities.BulkCSVSnapshotRow, 0, len(validRows))
	suppressed := 0
	for _, row := range validRows {
		if optOuts[row.PhoneNumber] {
			suppressed++
			continue
		}
		snapshot = append(snapshot, entities.BulkCSVSnapshotRow{
			Position:       row.Position,
			PhoneNumber:    row.PhoneNumber,
			Sender:         row.Sender,
			Content:        effectiveContent(file, row),
			SendAt:         row.SendAt,
			AttachmentURLs: append([]string(nil), row.AttachmentURLs...),
		})
	}
	if len(snapshot) == 0 {
		return nil, url.Values{"rows": {"Every recipient in this file has opted out of bulk messages."}}, nil
	}

	send := &entities.BulkCSVSend{
		ID:             uuid.New(),
		FileID:         file.ID,
		UserID:         userID,
		RequestID:      fmt.Sprintf("bulk-csv-%s", strings.ReplaceAll(uuid.NewString(), "-", "")),
		IdempotencyKey: params.IdempotencyKey,
		Status:         entities.BulkCSVSendStatusQueued,
		Total:          len(snapshot),
		Queued:         len(snapshot),
		Suppressed:     suppressed,
		Snapshot:       snapshot,
		CreatedAt:      now,
	}

	recipients := make([]*entities.BulkCSVSendRecipient, 0, len(snapshot))
	for _, row := range snapshot {
		recipients = append(recipients, &entities.BulkCSVSendRecipient{
			ID:             uuid.New(),
			SendID:         send.ID,
			UserID:         userID,
			FileID:         file.ID,
			Position:       row.Position,
			PhoneNumber:    row.PhoneNumber,
			Sender:         row.Sender,
			Content:        row.Content,
			SendAt:         row.SendAt,
			AttachmentURLs: pq.StringArray(row.AttachmentURLs),
			Status:         entities.BulkCSVRecipientStatusQueued,
			ScheduledAt:    &now,
			CreatedAt:      now,
			UpdatedAt:      now,
		})
	}

	if err := s.repository.StoreSendWithRecipients(ctx, send, recipients); err != nil {
		// A concurrent request may have inserted the same idempotency key.
		existing, loadErr := s.repository.LoadSendByIdempotencyKey(ctx, userID, params.IdempotencyKey)
		if loadErr == nil {
			return &BulkCSVSendResult{Send: existing, Created: false}, nil, nil
		}
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot store send"))
	}
	s.metrics.RecordSendCreated(ctx, len(snapshot), suppressed)

	if err := s.repository.UpdateFileMeta(ctx, userID, file.ID, entities.BulkCSVStatusSending, &now); err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot update CSV file status [%s]", file.ID))
	}

	return &BulkCSVSendResult{Send: send, Created: true}, nil, nil
}

// IndexSends lists send attempts for a saved CSV file.
func (s *BulkCSVService) IndexSends(ctx context.Context, userID entities.UserID, fileID uuid.UUID) ([]entities.BulkCSVSend, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	sends, err := s.repository.IndexSends(ctx, userID, fileID)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot list sends"))
	}
	return sends, nil
}

// LoadSend returns one send attempt.
func (s *BulkCSVService) LoadSend(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*entities.BulkCSVSend, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot load send [%s]", sendID))
	}
	return send, nil
}

// IndexRecipients lists the per-recipient state of one send.
func (s *BulkCSVService) IndexRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID, status string, limit int, offset int) ([]entities.BulkCSVSendRecipient, int64, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	if _, err := s.repository.LoadSend(ctx, userID, sendID); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}

	recipients, total, err := s.repository.IndexRecipients(ctx, userID, sendID, status, limit, offset)
	if err != nil {
		return nil, 0, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot list recipients for send [%s]", sendID))
	}
	return recipients, total, nil
}

// RetryRecipient requeues one terminal recipient for a fresh send attempt.
func (s *BulkCSVService) RetryRecipient(ctx context.Context, userID entities.UserID, sendID uuid.UUID, recipientID uuid.UUID) (*entities.BulkCSVSendRecipient, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, err
	}
	recipient, err := s.repository.LoadRecipient(ctx, userID, recipientID)
	if err != nil {
		return nil, err
	}
	if recipient.SendID != send.ID {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeNotFound, "recipient [%s] does not belong to send [%s]", recipientID, sendID))
	}

	recipient, err = s.repository.RetryRecipient(ctx, userID, recipientID, time.Now().UTC())
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot retry recipient [%s]", recipientID))
	}
	s.metrics.RecordRecipientStatus(ctx, recipient.Status)

	if _, err = s.repository.RefreshSendCounts(ctx, send.ID, time.Now().UTC()); err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh send [%s] after retry", send.ID))
	}
	return recipient, nil
}

// RetryFailedRecipients requeues every failed or expired recipient of a bulk
// send. Successful, queued and cancelled recipients are never touched, so a
// retry never duplicates a delivery that already went out.
// BulkCSVPauseResult is the outcome of pausing a send.
type BulkCSVPauseResult struct {
	Send      *entities.BulkCSVSend `json:"send"`
	Remaining int                   `json:"remaining"`
	Paused    bool                  `json:"paused"`
}

// BulkCSVResumeResult is the outcome of resuming a send.
type BulkCSVResumeResult struct {
	Send      *entities.BulkCSVSend `json:"send"`
	Remaining int                   `json:"remaining"`
	Requeued  int                   `json:"requeued"`
}

// Pause stops new submissions for a send. Messages already on the handset may
// still be sent; the server cannot recall them.
func (s *BulkCSVService) Pause(ctx context.Context, userID entities.UserID, sendID uuid.UUID, reason string) (*BulkCSVPauseResult, error) {
	ctx, span, ctxLogger := s.tracer.StartWithLogger(ctx, s.logger)
	defer span.End()

	if strings.TrimSpace(reason) == "" {
		reason = "manual"
	}

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, err
	}
	switch send.Status {
	case entities.BulkCSVSendStatusPaused:
		// Idempotent. Also retries a notification that failed earlier, which is
		// why the supervisor re-runs paused sends with no paused_notified_at.
		s.notifyPaused(ctx, send, reason)
		return &BulkCSVPauseResult{Send: send, Remaining: send.Remaining, Paused: true}, nil
	case entities.BulkCSVSendStatusQueued, entities.BulkCSVSendStatusSending:
	default:
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"send [%s] has already finished and cannot be paused", sendID,
		))
	}

	now := time.Now().UTC()
	paused, err := s.repository.PauseSend(ctx, userID, sendID, reason, now)
	if err != nil {
		return nil, err
	}
	if paused == nil {
		// Another worker moved the send while we were checking. Return the
		// current state instead of failing the request.
		current, loadErr := s.repository.LoadSend(ctx, userID, sendID)
		if loadErr != nil {
			return nil, loadErr
		}
		return &BulkCSVPauseResult{
			Send:      current,
			Remaining: current.Remaining,
			Paused:    current.Status == entities.BulkCSVSendStatusPaused,
		}, nil
	}

	// Disarm expiry while paused. Without this the expiry worker would keep
	// retrying the same messages and re-arming timers during the pause.
	refs, err := s.repository.ListMessageRefs(ctx, sendID)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot list in-flight messages for paused send [%s]", sendID))
	} else if len(refs) > 0 {
		messageIDs := make([]uuid.UUID, 0, len(refs))
		for index := range refs {
			messageIDs = append(messageIDs, refs[index].MessageID)
		}
		if err := s.messageService.HoldBulkExpiry(ctx, userID, messageIDs); err != nil {
			ctxLogger.Error(stacktrace.Propagate(err, "cannot hold expiry for paused send [%s]", sendID))
		}
	}

	updated, err := s.repository.RefreshSendCounts(ctx, sendID, now)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh paused send [%s]", sendID))
	}

	if err := s.repository.UpdateFileMeta(ctx, userID, updated.FileID, entities.BulkCSVStatusPaused, nil); err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot mark CSV file [%s] as paused", updated.FileID))
	}

	if updated.Remaining > 0 {
		s.notifyPaused(ctx, updated, reason)
	}

	s.metrics.RecordSendPaused(ctx, reason)
	return &BulkCSVPauseResult{Send: updated, Remaining: updated.Remaining, Paused: true}, nil
}

// notifyPaused sends the one-time Telegram pause notification. The repository
// claim makes it safe to call from both the API and the supervisor.
func (s *BulkCSVService) notifyPaused(ctx context.Context, send *entities.BulkCSVSend, reason string) {
	_, span, ctxLogger := s.tracer.StartWithLogger(ctx, s.logger)
	defer span.End()

	if send == nil || s.notifier == nil || send.Remaining <= 0 {
		return
	}
	if send.PausedNotifiedAt != nil {
		return
	}

	now := time.Now().UTC()
	claimed, err := s.repository.ClaimPauseNotification(ctx, send.ID, now)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot claim pause notification for send [%s]", send.ID))
		return
	}
	if !claimed {
		return
	}

	fileName := ""
	if file, fileErr := s.repository.LoadFile(ctx, send.UserID, send.FileID, false); fileErr == nil && file != nil {
		fileName = file.Name
	}
	if strings.TrimSpace(reason) == "" {
		reason = send.PauseReason
	}
	if notifyErr := s.notifier.NotifyPaused(ctx, send, fileName, reason); notifyErr != nil {
		// Release the claim so a later supervisor pass can retry.
		ctxLogger.Error(stacktrace.Propagate(notifyErr, "cannot notify admin about paused send [%s]", send.ID))
		if clearErr := s.repository.ClearPauseNotification(ctx, send.ID); clearErr != nil {
			ctxLogger.Error(stacktrace.Propagate(clearErr, "cannot clear failed pause notification for send [%s]", send.ID))
		}
	}
}

// Resume continues a paused send. Failed and expired recipients are re-queued
// with a new message generation; sent and delivered recipients are never touched.
func (s *BulkCSVService) Resume(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*BulkCSVResumeResult, error) {
	ctx, span, ctxLogger := s.tracer.StartWithLogger(ctx, s.logger)
	defer span.End()

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, err
	}
	switch send.Status {
	case entities.BulkCSVSendStatusPaused:
	case entities.BulkCSVSendStatusQueued, entities.BulkCSVSendStatusSending:
		return &BulkCSVResumeResult{Send: send, Remaining: send.Remaining, Requeued: 0}, nil
	default:
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"send [%s] has already finished and cannot be resumed", sendID,
		))
	}

	now := time.Now().UTC()
	resumed, err := s.repository.ResumeSend(ctx, userID, sendID, now)
	if err != nil {
		return nil, err
	}
	if resumed == nil {
		current, loadErr := s.repository.LoadSend(ctx, userID, sendID)
		if loadErr != nil {
			return nil, loadErr
		}
		return &BulkCSVResumeResult{Send: current, Remaining: current.Remaining, Requeued: 0}, nil
	}

	requeued, err := s.repository.RetryFailedRecipients(ctx, userID, sendID, now)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot requeue failed recipients while resuming send [%s]", sendID))
	}
	for range requeued {
		s.metrics.RecordRecipientStatus(ctx, entities.BulkCSVRecipientStatusQueued)
	}

	// Re-arm expiry for the recipients that are still in flight. The expiry is
	// based on the phone that owns each sender number.
	refs, err := s.repository.ListMessageRefs(ctx, sendID)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot list in-flight messages for resumed send [%s]", sendID))
	} else {
		bySender := make(map[string][]uuid.UUID)
		for index := range refs {
			bySender[refs[index].Sender] = append(bySender[refs[index].Sender], refs[index].MessageID)
		}
		for sender, messageIDs := range bySender {
			expiry := time.Hour
			if phone, phoneErr := s.phoneService.Load(ctx, userID, sender); phoneErr == nil && phone != nil {
				expiry = phone.MessageExpirationDuration()
			}
			if err := s.messageService.ReleaseBulkExpiry(ctx, userID, messageIDs, now.Add(expiry)); err != nil {
				ctxLogger.Error(stacktrace.Propagate(err, "cannot release expiry for resumed send [%s]", sendID))
			}
		}
	}

	// Move the notifications that were waiting behind the pause back to a
	// staggered schedule, otherwise they would all become due at once.
	if err := s.repository.RespacePendingNotifications(ctx, sendID, now); err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot respace notifications for resumed send [%s]", sendID))
	}

	updated, err := s.repository.RefreshSendCounts(ctx, sendID, now)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh resumed send [%s]", sendID))
	}

	if err := s.repository.UpdateFileMeta(ctx, userID, updated.FileID, entities.BulkCSVStatusSending, &now); err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot mark CSV file [%s] as sending after resume", updated.FileID))
	}

	s.metrics.RecordSendResumed(ctx)
	return &BulkCSVResumeResult{
		Send:      updated,
		Remaining: updated.Remaining,
		Requeued:  len(requeued),
	}, nil
}

// BulkCSVCancelResult is the outcome of cancelling a send.
type BulkCSVCancelResult struct {
	Send      *entities.BulkCSVSend `json:"send"`
	Remaining int                   `json:"remaining"`
	Cancelled int64                 `json:"cancelled"`
}

// Cancel abandons every recipient of a send that has not been delivered yet.
// Messages that already left the handset cannot be recalled; the ones still
// waiting on the phone are cancelled on a best-effort basis. The file stays in
// the library and can be broadcast again.
func (s *BulkCSVService) Cancel(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*BulkCSVCancelResult, error) {
	ctx, span, ctxLogger := s.tracer.StartWithLogger(ctx, s.logger)
	defer span.End()

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, err
	}
	switch send.Status {
	case entities.BulkCSVSendStatusCancelled:
		// Idempotent: a second click reports the same terminal state.
		return &BulkCSVCancelResult{Send: send, Remaining: send.Remaining, Cancelled: int64(send.Cancelled)}, nil
	case entities.BulkCSVSendStatusPaused, entities.BulkCSVSendStatusQueued, entities.BulkCSVSendStatusSending:
	default:
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"send [%s] has already finished and cannot be cancelled", sendID,
		))
	}

	now := time.Now().UTC()
	cancelledSend, err := s.repository.CancelSend(ctx, userID, sendID, now)
	if err != nil {
		return nil, err
	}
	if cancelledSend == nil {
		// Another worker finished the send between the load and the update.
		current, loadErr := s.repository.LoadSend(ctx, userID, sendID)
		if loadErr != nil {
			return nil, loadErr
		}
		if current.Status != entities.BulkCSVSendStatusCancelled {
			return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
				repositories.ErrCodeConflict,
				"send [%s] has already finished and cannot be cancelled", sendID,
			))
		}
		return &BulkCSVCancelResult{Send: current, Remaining: current.Remaining, Cancelled: int64(current.Cancelled)}, nil
	}

	// Mark the recipients cancelled first. The update returns every row it
	// touched, including the messages that were already waiting on a phone. A
	// worker that schedules a recipient after this point sees the status change
	// and cancels the message it just created.
	discardedRecipients, err := s.repository.CancelSendRecipients(ctx, userID, sendID, now)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot cancel recipients for send [%s]", sendID))
	}
	for range discardedRecipients {
		s.metrics.RecordRecipientStatus(ctx, entities.BulkCSVRecipientStatusCancelled)
	}

	// Recall the messages that have not left the handset yet. Failures are
	// expected for messages the phone already picked up, so they are logged and
	// the cancel continues.
	if s.messageService != nil {
		for index := range discardedRecipients {
			messageID := discardedRecipients[index].MessageID
			if messageID == nil {
				continue
			}
			if cancelErr := s.messageService.CancelMessage(ctx, userID, *messageID, "bulk-csv"); cancelErr != nil {
				ctxLogger.Warn(stacktrace.Propagate(cancelErr, "cannot cancel in-flight message [%s] for send [%s]", *messageID, sendID))
			}
		}
	}

	updated, err := s.repository.RefreshSendCounts(ctx, sendID, now)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh cancelled send [%s]", sendID))
	}

	// The terminal send releases ux_bulk_csv_sends_active_file, so the file can
	// be broadcast again. If the admin already started a new send, that send
	// owns the status and the worker moves the file back to sending.
	if err := s.repository.UpdateFileMeta(ctx, userID, updated.FileID, entities.BulkCSVStatusReady, nil); err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot mark CSV file [%s] as ready after cancel", updated.FileID))
	}

	s.metrics.RecordSendCancelled(ctx)
	return &BulkCSVCancelResult{
		Send:      updated,
		Remaining: updated.Remaining,
		Cancelled: int64(len(discardedRecipients)),
	}, nil
}

func (s *BulkCSVService) RetryFailedRecipients(ctx context.Context, userID entities.UserID, sendID uuid.UUID) (*BulkCSVRetryFailedResult, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, err
	}
	if send.Status == entities.BulkCSVSendStatusPaused {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"send [%s] is paused; resume it instead of retrying individual failures", sendID,
		))
	}
	if send.CompletedAt == nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(
			repositories.ErrCodeConflict,
			"send [%s] is still in progress", sendID,
		))
	}

	now := time.Now().UTC()
	totalFailed := send.Failed

	recipients, err := s.repository.RetryFailedRecipients(ctx, userID, sendID, now)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot retry failed recipients for send [%s]", sendID))
	}

	result := &BulkCSVRetryFailedResult{
		Send:         send,
		RetriedCount: len(recipients),
		TotalFailed:  totalFailed,
	}
	if len(recipients) == 0 {
		return result, nil
	}

	for range recipients {
		s.metrics.RecordRecipientStatus(ctx, entities.BulkCSVRecipientStatusQueued)
	}

	// Queued recipients move the send back to "sending" and clear its
	// completion time inside RefreshSendCounts, so the worker can complete it
	// again once the retried messages reach a terminal state.
	send, err = s.repository.RefreshSendCounts(ctx, sendID, now)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh send [%s] after retry", sendID))
	}
	result.Send = send

	if err := s.repository.UpdateFileMeta(ctx, userID, send.FileID, entities.BulkCSVStatusSending, &now); err != nil {
		s.logger.Error(stacktrace.Propagate(err, "cannot mark CSV file [%s] as sending after retry", send.FileID))
	}

	return result, nil
}

// CancelRecipient cancels one recipient, including its unsent message when possible.
func (s *BulkCSVService) CancelRecipient(ctx context.Context, userID entities.UserID, sendID uuid.UUID, recipientID uuid.UUID) (*entities.BulkCSVSendRecipient, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	send, err := s.repository.LoadSend(ctx, userID, sendID)
	if err != nil {
		return nil, err
	}
	recipient, err := s.repository.LoadRecipient(ctx, userID, recipientID)
	if err != nil {
		return nil, err
	}
	if recipient.SendID != send.ID {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeNotFound, "recipient [%s] does not belong to send [%s]", recipientID, sendID))
	}

	switch recipient.Status {
	case entities.BulkCSVRecipientStatusQueued,
		entities.BulkCSVRecipientStatusSubmitting,
		entities.BulkCSVRecipientStatusFailed,
		entities.BulkCSVRecipientStatusExpired,
		entities.BulkCSVRecipientStatusCancelled:
		// No message is active, or it already reached a terminal state.
	case entities.BulkCSVRecipientStatusScheduled, entities.BulkCSVRecipientStatusSending:
		if recipient.MessageID == nil {
			return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "recipient [%s] has no cancellable message", recipientID))
		}
		if s.messageService == nil {
			return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "recipient [%s] is already scheduled", recipientID))
		}
		if err = s.messageService.CancelMessage(ctx, userID, *recipient.MessageID, "bulk-csv"); err != nil {
			return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot cancel message for recipient [%s]", recipientID))
		}
	case entities.BulkCSVRecipientStatusSent, entities.BulkCSVRecipientStatusDelivered:
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "recipient [%s] has already been sent", recipientID))
	default:
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.NewErrorWithCode(repositories.ErrCodeConflict, "recipient [%s] has unknown status [%s]", recipientID, recipient.Status))
	}

	recipient, err = s.repository.CancelRecipient(ctx, userID, recipientID, time.Now().UTC())
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot cancel recipient [%s]", recipientID))
	}
	s.metrics.RecordRecipientStatus(ctx, recipient.Status)

	updatedSend, err := s.repository.RefreshSendCounts(ctx, send.ID, time.Now().UTC())
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh send [%s] after cancel", send.ID))
	}
	s.finalizeFile(ctx, updatedSend)
	return recipient, nil
}

// UpdateRecipientFromMessage applies a message lifecycle event to its bulk recipient.
func (s *BulkCSVService) UpdateRecipientFromMessage(ctx context.Context, userID entities.UserID, messageID uuid.UUID, status string, timestamp time.Time, lastError string) error {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	recipient, err := s.repository.UpdateRecipientByMessageID(ctx, userID, messageID, status, timestamp, lastError)
	if err != nil {
		return s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot update bulk recipient for message [%s]", messageID))
	}
	if recipient == nil {
		return nil
	}
	s.metrics.RecordRecipientStatus(ctx, status)

	switch status {
	case entities.BulkCSVRecipientStatusSent, entities.BulkCSVRecipientStatusDelivered:
		if err := s.repository.MarkSendProgress(ctx, recipient.SendID, timestamp); err != nil {
			s.logger.Error(stacktrace.Propagate(err, "cannot record delivery progress for send [%s]", recipient.SendID))
		}
	case entities.BulkCSVRecipientStatusFailed, entities.BulkCSVRecipientStatusExpired:
		if err := s.repository.MarkSendFailure(ctx, recipient.SendID, timestamp); err != nil {
			s.logger.Error(stacktrace.Propagate(err, "cannot record failure for send [%s]", recipient.SendID))
		}
	}

	send, err := s.repository.RefreshSendCounts(ctx, recipient.SendID, timestamp)
	if err != nil {
		return s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot refresh send [%s]", recipient.SendID))
	}
	s.finalizeFile(ctx, send)
	return nil
}

func (s *BulkCSVService) finalizeFile(ctx context.Context, send *entities.BulkCSVSend) {
	if send == nil || send.CompletedAt == nil {
		return
	}
	status := entities.BulkCSVStatusReady
	if send.Scheduled > 0 {
		status = entities.BulkCSVStatusSent
	}
	if err := s.repository.UpdateFileMeta(ctx, send.UserID, send.FileID, status, send.CompletedAt); err != nil {
		s.logger.Error(stacktrace.Propagate(err, "cannot finalize CSV file [%s]", send.FileID))
	}
}

// ListOptOuts lists suppressed recipients.
func (s *BulkCSVService) ListOptOuts(ctx context.Context, userID entities.UserID) ([]entities.BulkOptOut, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	optOuts, err := s.repository.IndexOptOuts(ctx, userID)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot list opt-outs"))
	}
	return optOuts, nil
}

// AddOptOut suppresses a recipient for future bulk sends.
func (s *BulkCSVService) AddOptOut(ctx context.Context, userID entities.UserID, phoneNumber string, reason string, source string) (*entities.BulkOptOut, url.Values, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	number, err := normalizePhoneNumber(phoneNumber)
	if err != nil {
		return nil, url.Values{"phone_number": {err.Error()}}, nil
	}
	optOut := &entities.BulkOptOut{
		ID:          uuid.New(),
		UserID:      userID,
		PhoneNumber: number,
		Reason:      strings.TrimSpace(reason),
		Source:      strings.TrimSpace(source),
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.repository.UpsertOptOut(ctx, optOut); err != nil {
		return nil, nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot add opt-out"))
	}
	return optOut, nil, nil
}

// RemoveOptOut removes a manual suppression.
func (s *BulkCSVService) RemoveOptOut(ctx context.Context, userID entities.UserID, phoneNumber string) error {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	number, err := normalizePhoneNumber(phoneNumber)
	if err != nil {
		return stacktrace.Propagate(err, "invalid phone number [%s]", phoneNumber)
	}
	if err := s.repository.DeleteOptOut(ctx, userID, number); err != nil {
		return s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot remove opt-out"))
	}
	return nil
}

// IsOptOutKeyword reports whether an inbound message is exactly a STOP keyword.
func IsOptOutKeyword(content string) bool {
	normalized := strings.ToLower(strings.TrimSpace(content))
	normalized = strings.TrimFunc(normalized, func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSpace(r)
	})
	normalized = strings.Join(strings.Fields(normalized), " ")
	_, ok := bulkOptOutKeywords[normalized]
	return ok
}

func (s *BulkCSVService) validateRows(ctx context.Context, userID entities.UserID, file *entities.BulkCSVFile, rows []*entities.BulkCSVRow) ([]string, error) {
	ctx, span := s.tracer.Start(ctx)
	defer span.End()

	now := time.Now().UTC()
	seenPhones := make(map[string]int, len(rows))
	senderErrors := make(map[string]string)
	validSenders := make(map[string]bool)

	for index, row := range rows {
		errors := make([]string, 0)
		existingError := strings.TrimSpace(row.ValidationError)
		preserveExistingError := strings.HasPrefix(existingError, "The SendTime [")
		row.ValidationError = ""
		number, err := normalizePhoneNumber(row.PhoneNumber)
		if err != nil {
			errors = append(errors, err.Error())
		} else {
			row.PhoneNumber = number
			if firstIndex, exists := seenPhones[number]; exists {
				errors = append(errors, fmt.Sprintf("Duplicate recipient (already used in row %d).", firstIndex+1))
			} else {
				seenPhones[number] = index
			}
		}

		sender := strings.TrimSpace(row.Sender)
		if sender == "" {
			sender = strings.TrimSpace(file.DefaultSender)
		}
		if sender == "" {
			errors = append(errors, "The sender phone number is required.")
		} else if normalized, normalizeErr := normalizePhoneNumber(sender); normalizeErr != nil {
			errors = append(errors, fmt.Sprintf("The sender [%s] is not a valid E.164 phone number.", sender))
		} else {
			row.Sender = normalized
			validSenders[normalized] = true
		}

		content := effectiveContent(file, row)
		if strings.TrimSpace(content) == "" {
			errors = append(errors, "The message content is required.")
		} else if len([]byte(content)) > BulkCSVMaxContentBytes {
			errors = append(errors, fmt.Sprintf("The message content must be at most %d bytes.", BulkCSVMaxContentBytes))
		}

		if row.SendAt != nil {
			if row.SendAt.After(now.Add(BulkCSVMaxSendHours * time.Hour)) {
				errors = append(errors, "The send time cannot be more than 20 days in the future.")
			}
		}

		if len(row.AttachmentURLs) > BulkCSVMaxAttachments {
			errors = append(errors, fmt.Sprintf("You cannot attach more than %d files per message.", BulkCSVMaxAttachments))
		}
		for _, attachment := range row.AttachmentURLs {
			parsedURL, parseErr := url.ParseRequestURI(strings.TrimSpace(attachment))
			if parseErr != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
				errors = append(errors, fmt.Sprintf("The attachment URL [%s] is invalid.", attachment))
			}
		}

		if preserveExistingError {
			errors = append([]string{existingError}, errors...)
		}
		row.ValidationError = strings.Join(errors, " ")
		row.UpdatedAt = now
		if row.CreatedAt.IsZero() {
			row.CreatedAt = now
		}
	}

	phoneNumbers := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.PhoneNumber != "" {
			phoneNumbers = append(phoneNumbers, row.PhoneNumber)
		}
	}
	owners, err := s.repository.RecipientOwners(ctx, userID, phoneNumbers, file.ID)
	if err != nil {
		return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot check recipient ownership"))
	}
	for _, row := range rows {
		if owner, exists := owners[row.PhoneNumber]; exists && row.PhoneNumber != "" {
			row.ValidationError = strings.TrimSpace(row.ValidationError + " " + fmt.Sprintf("Recipient already exists in [%s]. Remove it there before adding it here.", owner))
		}
	}

	for _, row := range rows {
		if row.Sender == "" || !validSenders[row.Sender] {
			continue
		}
		if _, exists := senderErrors[row.Sender]; exists {
			continue
		}
		if _, err := s.phoneService.Load(ctx, userID, row.Sender); err != nil {
			if stacktrace.GetCode(err) == repositories.ErrCodeNotFound {
				senderErrors[row.Sender] = fmt.Sprintf("The sender [%s] is not registered on your account.", row.Sender)
				continue
			}
			return nil, s.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot validate sender [%s]", row.Sender))
		}
		senderErrors[row.Sender] = ""
	}
	for _, row := range rows {
		if message, exists := senderErrors[row.Sender]; exists && message != "" {
			row.ValidationError = strings.TrimSpace(row.ValidationError + " " + message)
		}
	}

	warnings := make([]string, 0, 2)
	invalid := 0
	for _, row := range rows {
		if row.ValidationError != "" {
			invalid++
		}
	}
	if invalid > 0 {
		warnings = append(warnings, fmt.Sprintf("%d of %d rows need attention before sending.", invalid, len(rows)))
	}
	return warnings, nil
}

func recipientConflictMessages(rows []*entities.BulkCSVRow) []string {
	messages := make([]string, 0)
	seen := make(map[string]bool)
	for _, row := range rows {
		if !strings.Contains(row.ValidationError, "Duplicate recipient") &&
			!strings.Contains(row.ValidationError, "Recipient already exists in [") {
			continue
		}
		if seen[row.ValidationError] {
			continue
		}
		seen[row.ValidationError] = true
		messages = append(messages, fmt.Sprintf("Row %d: %s", row.Position+1, row.ValidationError))
	}
	return messages
}

func parseBulkCSV(content []byte) ([]string, []parsedCSVRow, error) {
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(content, []byte{0xEF, 0xBB, 0xBF})))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil {
		if err == io.EOF {
			return nil, nil, fmt.Errorf("The uploaded CSV file is empty.")
		}
		return nil, nil, fmt.Errorf("Cannot read the CSV header: %v", err)
	}
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
	}

	columns := make(map[string]int)
	for index, name := range header {
		canonical := canonicalCSVHeader(name)
		if canonical != "" {
			if _, exists := columns[canonical]; !exists {
				columns[canonical] = index
			}
		}
	}
	if _, hasPhone := columns["phone"]; !hasPhone {
		return header, nil, fmt.Errorf("The CSV file must contain a ToPhoneNumber (or phone) column.")
	}

	rows := make([]parsedCSVRow, 0)
	for line := 2; ; line++ {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return header, nil, fmt.Errorf("Cannot read row %d: %v", line, readErr)
		}
		if isEmptyRecord(record) {
			continue
		}

		get := func(name string) string {
			if index, ok := columns[name]; ok && index < len(record) {
				return strings.TrimSpace(record[index])
			}
			return ""
		}
		extra := make(map[string]string)
		for index, name := range header {
			if index >= len(record) || canonicalCSVHeader(name) != "" {
				continue
			}
			if value := strings.TrimSpace(record[index]); value != "" {
				extra[name] = value
			}
		}

		parsed := parsedCSVRow{
			phoneNumber:       get("phone"),
			sender:            get("sender"),
			content:           get("content"),
			sendTime:          get("send_time"),
			attachmentURLs:    get("attachments"),
			extra:             extra,
			originalRowNumber: line,
		}
		rows = append(rows, parsed)
	}
	return header, rows, nil
}

func normalizeContactInputs(raw []string) ([]string, []BulkCSVInvalidNumber, int) {
	unique := make([]string, 0, len(raw))
	invalid := make([]BulkCSVInvalidNumber, 0)
	seen := make(map[string]bool, len(raw))
	duplicates := 0
	for _, value := range raw {
		number, err := normalizePhoneNumber(value)
		if err != nil {
			invalid = append(invalid, BulkCSVInvalidNumber{Value: strings.TrimSpace(value), Reason: err.Error()})
			continue
		}
		if seen[number] {
			duplicates++
			continue
		}
		seen[number] = true
		unique = append(unique, number)
	}
	return unique, invalid, duplicates
}

func summaryColumns(headers []string) (string, string) {
	var contactColumn, contentColumn string
	for _, header := range headers {
		switch canonicalCSVHeader(header) {
		case "phone":
			if contactColumn == "" {
				contactColumn = strings.TrimSpace(header)
			}
		case "content":
			if contentColumn == "" {
				contentColumn = strings.TrimSpace(header)
			}
		}
	}
	return contactColumn, contentColumn
}

func previewText(value string, maxBytes int) string {
	if maxBytes <= 0 || len(value) <= maxBytes {
		return value
	}
	cut := value[:maxBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

func canonicalCSVHeader(header string) string {
	normalized := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(header, "\ufeff")))
	normalized = strings.NewReplacer(" ", "", "_", "", "-", "", "(", "", ")", "").Replace(normalized)
	switch normalized {
	case "fromphonenumber", "from", "fromphone", "sender", "owner", "sendernumber":
		return "sender"
	case "tophonenumber", "to", "tophone", "phone", "phonenumber", "recipient", "contact":
		return "phone"
	case "content", "message", "messagecontent", "body", "text":
		return "content"
	case "sendtime", "sendtimeoptional", "sendat", "scheduledat", "schedule":
		return "send_time"
	case "attachmenturls", "attachmenturlsoptional", "attachments", "attachment", "urls":
		return "attachments"
	default:
		return ""
	}
}

func newBulkCSVRow(fileID uuid.UUID, position int, parsed parsedCSVRow, sender string, override *string, location *time.Location) *entities.BulkCSVRow {
	now := time.Now().UTC()
	row := &entities.BulkCSVRow{
		ID:                uuid.New(),
		FileID:            fileID,
		Position:          position,
		PhoneNumber:       strings.TrimSpace(parsed.phoneNumber),
		Sender:            strings.TrimSpace(sender),
		ContentOverride:   override,
		AttachmentURLs:    pq.StringArray(splitAttachments(parsed.attachmentURLs)),
		Extra:             parsed.extra,
		OriginalRowNumber: &parsed.originalRowNumber,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if parsed.sendTime != "" {
		if sendAt := parseSendTime(parsed.sendTime, location); sendAt != nil {
			row.SendAt = sendAt
		} else {
			row.ValidationError = fmt.Sprintf("The SendTime [%s] is not a valid date. Use RFC3339 or YYYY-MM-DDTHH:MM:SS.", parsed.sendTime)
		}
	}
	return row
}

func setBulkCSVCounts(file *entities.BulkCSVFile, rows []*entities.BulkCSVRow) {
	file.RowCount = len(rows)
	file.ValidCount = 0
	for _, row := range rows {
		if row.ValidationError == "" {
			file.ValidCount++
		}
	}
	file.InvalidCount = file.RowCount - file.ValidCount
	if file.InvalidCount > 0 {
		file.Status = entities.BulkCSVStatusDraft
	} else if file.RowCount > 0 {
		file.Status = entities.BulkCSVStatusReady
	}
}

func effectiveContent(file *entities.BulkCSVFile, row *entities.BulkCSVRow) string {
	if row.ContentOverride != nil {
		return strings.TrimSpace(*row.ContentOverride)
	}
	return strings.TrimSpace(file.DefaultContent)
}

func commonContent(rows []parsedCSVRow) string {
	content := ""
	for _, row := range rows {
		value := strings.TrimSpace(row.content)
		if value == "" {
			continue
		}
		if content == "" {
			content = value
			continue
		}
		if value != content {
			return ""
		}
	}
	return content
}

func normalizePhoneNumber(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("The phone number is required.")
	}
	value = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(value)
	if strings.HasPrefix(value, "00") {
		value = "+" + value[2:]
	} else if len(value) == 10 && value[0] == '0' && isDigits(value[1:]) {
		value = "+251" + value[1:]
	} else if len(value) == 9 && value[0] == '9' && isDigits(value) {
		value = "+251" + value
	} else if len(value) == 12 && strings.HasPrefix(value, "251") && isDigits(value) {
		value = "+" + value
	} else if len(value) >= 10 && len(value) <= 15 && isDigits(value) {
		value = "+" + value
	}
	number, err := phonenumbers.Parse(value, phonenumbers.UNKNOWN_REGION)
	if err != nil || !phonenumbers.IsValidNumber(number) {
		return "", fmt.Errorf("The phone number [%s] is not a valid E.164 phone number.", raw)
	}
	return phonenumbers.Format(number, phonenumbers.E164), nil
}

func isDigits(value string) bool {
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return value != ""
}

func parseSendTime(raw string, location *time.Location) *time.Time {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		utc := parsed.UTC()
		return &utc
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.ParseInLocation(layout, value, location); err == nil {
			utc := parsed.UTC()
			return &utc
		}
	}
	return nil
}

func splitAttachments(raw string) []string {
	result := make([]string, 0)
	for _, value := range strings.Split(raw, ",") {
		if cleaned := strings.TrimSpace(value); cleaned != "" {
			result = append(result, cleaned)
		}
	}
	return result
}

func cleanStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if cleaned := strings.TrimSpace(value); cleaned != "" {
			result = append(result, cleaned)
		}
	}
	return result
}

func isEmptyRecord(record []string) bool {
	for _, value := range record {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}

func dereferenceRows(rows []*entities.BulkCSVRow) []entities.BulkCSVRow {
	result := make([]entities.BulkCSVRow, 0, len(rows))
	for _, row := range rows {
		result = append(result, *row)
	}
	return result
}

func formatInt(value int) string {
	return strconv.Itoa(value)
}
