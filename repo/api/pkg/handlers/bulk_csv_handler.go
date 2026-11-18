package handlers

import (
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/NdoleStudio/httpsms/pkg/requests"
	"github.com/NdoleStudio/httpsms/pkg/services"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/davecgh/go-spew/spew"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"
)

// BulkCSVHandler handles saved CSV library requests.
type BulkCSVHandler struct {
	handler
	logger         telemetry.Logger
	tracer         telemetry.Tracer
	service        *services.BulkCSVService
	billingService *services.BillingService
}

// NewBulkCSVHandler creates a new BulkCSVHandler.
func NewBulkCSVHandler(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	service *services.BulkCSVService,
	billingService *services.BillingService,
) *BulkCSVHandler {
	return &BulkCSVHandler{
		logger:         logger.WithService(fmt.Sprintf("%T", &BulkCSVHandler{})),
		tracer:         tracer,
		service:        service,
		billingService: billingService,
	}
}

// RegisterRoutes registers saved CSV library routes.
func (h *BulkCSVHandler) RegisterRoutes(router fiber.Router, middlewares ...fiber.Handler) {
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-files", middlewares, h.Index)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files", middlewares, h.Import)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files/apply-content", middlewares, h.ApplyContent)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-files/summary", middlewares, h.Summary)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files/contacts/check", middlewares, h.CheckContacts)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-files/:fileID", middlewares, h.Get)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files/:fileID/rows", middlewares, h.AddRow)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files/:fileID/rows/bulk", middlewares, h.AddRows)
	h.register(router, fiber.MethodPut, "/v1/bulk-csv-files/:fileID", middlewares, h.Update)
	h.register(router, fiber.MethodDelete, "/v1/bulk-csv-files/:fileID", middlewares, h.Delete)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files/:fileID/duplicate", middlewares, h.Duplicate)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-files/:fileID/export", middlewares, h.Export)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-files/:fileID/preflight", middlewares, h.Preflight)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-files/:fileID/send", middlewares, h.Send)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-files/:fileID/sends", middlewares, h.IndexSends)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-sends/:sendID", middlewares, h.GetSend)
	h.register(router, fiber.MethodGet, "/v1/bulk-csv-sends/:sendID/recipients", middlewares, h.IndexRecipients)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-sends/:sendID/pause", middlewares, h.Pause)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-sends/:sendID/resume", middlewares, h.Resume)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-sends/:sendID/cancel", middlewares, h.Cancel)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-sends/:sendID/recipients/:recipientID/retry", middlewares, h.RetryRecipient)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-sends/:sendID/retry-failed", middlewares, h.RetryFailedRecipients)
	h.register(router, fiber.MethodPost, "/v1/bulk-csv-sends/:sendID/recipients/:recipientID/cancel", middlewares, h.CancelRecipient)
	h.register(router, fiber.MethodGet, "/v1/bulk-opt-outs", middlewares, h.IndexOptOuts)
	h.register(router, fiber.MethodPost, "/v1/bulk-opt-outs", middlewares, h.StoreOptOut)
	h.register(router, fiber.MethodDelete, "/v1/bulk-opt-outs/:phoneNumber", middlewares, h.DeleteOptOut)
}

// Index lists saved CSV files for the authenticated user.
func (h *BulkCSVHandler) Index(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	limit, _ := strconv.Atoi(c.Query("limit", "50"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	files, total, err := h.service.Index(ctx, h.userIDFomContext(c), limit, offset)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot list CSV files"))
		return h.responseInternalServerError(c)
	}
	return h.responseOK(c, fmt.Sprintf("fetched %d CSV %s", len(files), h.pluralize("file", len(files))), fiber.Map{
		"files": files,
		"total": total,
	})
}

// Import uploads and parses a CSV file.
func (h *BulkCSVHandler) Import(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	header, err := c.FormFile("document")
	if err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot read CSV document"))
		return h.responseBadRequest(c, err)
	}
	if strings.ToLower(filepath.Ext(header.Filename)) != ".csv" {
		return h.responseUnprocessableEntity(c, url.Values{
			"document": {"Only CSV files can be saved in the library. Export Excel files as CSV first."},
		}, "validation errors while importing CSV")
	}
	if header.Size >= services.BulkCSVMaxFileBytes {
		return h.responseUnprocessableEntity(c, url.Values{
			"document": {fmt.Sprintf("The CSV file must be less than %d bytes.", services.BulkCSVMaxFileBytes)},
		}, "validation errors while importing CSV")
	}

	file, err := header.Open()
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot open CSV document"))
		return h.responseInternalServerError(c)
	}
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(file)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot read CSV document"))
		return h.responseInternalServerError(c)
	}

	defaultSender := c.FormValue("default_sender")
	if defaultSender == "" {
		defaultSender = c.FormValue("sender")
	}
	name := c.FormValue("name")
	if name == "" {
		name = header.Filename
	}

	result, warnings, validationErrors, err := h.service.Import(
		ctx,
		h.userIDFomContext(c),
		header.Filename,
		content,
		name,
		defaultSender,
		c.FormValue("default_content"),
	)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot import CSV file"))
		return h.responseInternalServerError(c)
	}
	if len(validationErrors) > 0 {
		ctxLogger.Warn(stacktrace.NewError("validation errors [%s] while importing CSV [%s]", spew.Sdump(validationErrors), header.Filename))
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while importing CSV")
	}

	message := fmt.Sprintf("imported %d recipients", result.RowCount)
	if len(warnings) > 0 {
		message = fmt.Sprintf("%s with %d needing attention", message, result.InvalidCount)
	}
	return h.responseCreated(c, message, result)
}

// Summary returns the contact-library summary for the authenticated user.
func (h *BulkCSVHandler) Summary(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	summary, err := h.service.Summary(ctx, h.userIDFomContext(c))
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot summarize CSV files"))
		return h.responseInternalServerError(c)
	}
	return h.responseOK(c, fmt.Sprintf("fetched %d CSV %s", summary.Total, h.pluralize("file", summary.Total)), summary)
}

// CheckContacts reports which contacts already exist in the library.
func (h *BulkCSVHandler) CheckContacts(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	var request requests.BulkCSVContactCheck
	if err := c.Bind().Body(&request); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot bind contact check"))
		return h.responseBadRequest(c, err)
	}
	result, validationErrors, err := h.service.CheckContacts(ctx, h.userIDFomContext(c), services.BulkCSVCheckParams{
		PhoneNumbers: request.PhoneNumbers,
	})
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot check contacts")
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while checking contacts")
	}
	return h.responseOK(c, fmt.Sprintf("checked %d phone numbers", result.InputCount), result)
}

// Get returns one saved CSV file with its rows.
func (h *BulkCSVHandler) Get(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	file, err := h.service.Load(ctx, h.userIDFomContext(c), fileID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot load CSV file")
	}
	return h.responseOK(c, "CSV file fetched successfully", file)
}

// Update saves a full CSV document.
func (h *BulkCSVHandler) Update(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	var request requests.BulkCSVUpdate
	if err := c.Bind().Body(&request); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot bind CSV update"))
		return h.responseBadRequest(c, err)
	}

	file, validationErrors, err := h.service.Update(ctx, h.userIDFomContext(c), fileID, services.BulkCSVUpdateParams{
		Name:           request.Name,
		DefaultSender:  request.DefaultSender,
		DefaultContent: request.DefaultContent,
		Revision:       request.Revision,
		Rows:           request.Rows,
	})
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot update CSV file")
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while saving CSV")
	}
	return h.responseOK(c, "CSV file saved successfully", file)
}

// ApplyContent replaces shared content in several saved CSV files.
func (h *BulkCSVHandler) ApplyContent(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	var request requests.BulkCSVApplyContent
	if err := c.Bind().Body(&request); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot bind bulk CSV content apply"))
		return h.responseBadRequest(c, err)
	}
	result, validationErrors, err := h.service.ApplyContent(ctx, h.userIDFomContext(c), services.BulkCSVApplyContentParams{
		Content:        request.Content,
		ClearOverrides: request.ClearOverrides,
		Files:          request.Files,
	})
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot apply CSV content")
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while applying CSV content")
	}
	return h.responseOK(c, fmt.Sprintf("updated content in %d CSV %s", result.Updated, h.pluralize("file", result.Updated)), result)
}

// AddRow appends one recipient to a saved CSV file.
func (h *BulkCSVHandler) AddRow(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	var request requests.BulkCSVAddRow
	if err := c.Bind().Body(&request); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot bind bulk CSV add row"))
		return h.responseBadRequest(c, err)
	}
	result, validationErrors, err := h.service.AddRow(ctx, h.userIDFomContext(c), fileID, services.BulkCSVAddRowParams{
		PhoneNumber: request.PhoneNumber,
		Sender:      request.Sender,
		Revision:    request.Revision,
	})
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot add CSV recipient")
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while adding recipient")
	}
	return h.responseCreated(c, "recipient added successfully", result)
}

// AddRows appends several recipients to a saved CSV file.
func (h *BulkCSVHandler) AddRows(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	var request requests.BulkCSVAddRows
	if err := c.Bind().Body(&request); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot bind bulk CSV add rows"))
		return h.responseBadRequest(c, err)
	}
	result, validationErrors, err := h.service.AddRows(ctx, h.userIDFomContext(c), fileID, services.BulkCSVAddRowsParams{
		PhoneNumbers: request.PhoneNumbers,
		Revision:     request.Revision,
		MaxRows:      request.MaxRows,
	})
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot append CSV recipients")
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while appending recipients")
	}
	return h.responseCreated(c, fmt.Sprintf("added %d recipients", result.AddedCount), result)
}

// Delete removes a saved CSV file.
func (h *BulkCSVHandler) Delete(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	if err := h.service.Delete(ctx, h.userIDFomContext(c), fileID); err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot delete CSV file")
	}
	return h.responseOK(c, "CSV file deleted successfully", fiber.Map{"id": fileID})
}

// Duplicate copies a saved CSV file.
func (h *BulkCSVHandler) Duplicate(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	file, err := h.service.Duplicate(ctx, h.userIDFomContext(c), fileID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot duplicate CSV file")
	}
	return h.responseCreated(c, "CSV file duplicated successfully", file)
}

// Export downloads a saved file as an httpSMS-compatible CSV.
func (h *BulkCSVHandler) Export(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	content, filename, err := h.service.Export(ctx, h.userIDFomContext(c), fileID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot export CSV file")
	}
	c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
	c.Set(fiber.HeaderContentDisposition, fmt.Sprintf("attachment; filename=%q", filename))
	return c.Send(content)
}

// Preflight summarizes validation, duplicates, and suppressions before sending.
func (h *BulkCSVHandler) Preflight(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	preflight, err := h.service.Preflight(ctx, h.userIDFomContext(c), fileID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot preflight CSV file")
	}
	return h.responseOK(c, "CSV preflight fetched successfully", preflight)
}

// Send queues every valid, unsuppressed row.
func (h *BulkCSVHandler) Send(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	var request requests.BulkCSVSend
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&request); err != nil {
			ctxLogger.Warn(stacktrace.Propagate(err, "cannot bind CSV send"))
			return h.responseBadRequest(c, err)
		}
	}

	userID := h.userIDFomContext(c)
	file, err := h.service.Load(ctx, userID, fileID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot load CSV file")
	}
	if msg := h.billingService.IsEntitledWithCount(ctx, userID, uint(file.ValidCount)); msg != nil {
		ctxLogger.Warn(stacktrace.NewError("user [%s] is not entitled to send [%d] messages", userID, file.ValidCount))
		return h.responsePaymentRequired(c, *msg)
	}

	result, validationErrors, err := h.service.Send(ctx, userID, fileID, services.BulkCSVSendParams{
		IdempotencyKey: c.Get("Idempotency-Key"),
		Source:         c.OriginalURL(),
		Revision:       request.Revision,
	})
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This file already has an active send. Resume, cancel, or stop it before starting another.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot send CSV file")
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while sending CSV")
	}
	if !result.Created {
		return h.responseOK(c, "This batch has already been queued", result)
	}
	return h.responseAcceptedWithData(c, fmt.Sprintf("queued %d messages", result.Send.Queued+result.Send.Scheduled), result)
}

// IndexSends lists send attempts for a saved CSV file.
func (h *BulkCSVHandler) IndexSends(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	fileID, ok := h.fileID(c)
	if !ok {
		return h.responseBadRequest(c, fmt.Errorf("invalid file ID"))
	}
	sends, err := h.service.IndexSends(ctx, h.userIDFomContext(c), fileID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot list sends")
	}
	return h.responseOK(c, fmt.Sprintf("fetched %d %s", len(sends), h.pluralize("send", len(sends))), sends)
}

// GetSend returns one send attempt.
func (h *BulkCSVHandler) GetSend(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	send, err := h.service.LoadSend(ctx, h.userIDFomContext(c), sendID)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot load send")
	}
	return h.responseOK(c, "send fetched successfully", send)
}

// IndexRecipients lists per-recipient progress for one send.
func (h *BulkCSVHandler) IndexRecipients(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	limit, _ := strconv.Atoi(c.Query("limit", "100"))
	offset, _ := strconv.Atoi(c.Query("offset", "0"))
	recipients, total, err := h.service.IndexRecipients(
		ctx,
		h.userIDFomContext(c),
		sendID,
		strings.TrimSpace(c.Query("status")),
		limit,
		offset,
	)
	if err != nil {
		return h.handleServiceError(c, ctxLogger, err, "cannot list send recipients")
	}
	return h.responseOK(c, fmt.Sprintf("fetched %d recipients", len(recipients)), fiber.Map{
		"recipients": recipients,
		"total":      total,
	})
}

// RetryRecipient requeues one failed or expired recipient.
func (h *BulkCSVHandler) RetryRecipient(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	recipientID, err := uuid.Parse(c.Params("recipientID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	recipient, err := h.service.RetryRecipient(ctx, h.userIDFomContext(c), sendID, recipientID)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This recipient can no longer be retried. Refresh the progress list and try again.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot retry send recipient")
	}
	return h.responseOK(c, "recipient queued for retry", recipient)
}

// RetryFailedRecipients requeues every failed or expired recipient in a send.
func (h *BulkCSVHandler) RetryFailedRecipients(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}

	result, err := h.service.RetryFailedRecipients(ctx, h.userIDFomContext(c), sendID)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This batch is still in progress or paused. Resume it or wait for it to finish before retrying failed messages.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot retry failed send recipients")
	}

	message := "no failed or expired messages to retry"
	if result.RetriedCount > 0 {
		message = fmt.Sprintf(
			"%d of %d failed or expired messages queued for retry",
			result.RetriedCount,
			result.TotalFailed,
		)
		if skipped := result.TotalFailed - result.RetriedCount; skipped > 0 {
			message = fmt.Sprintf(
				"%d of %d failed or expired messages queued for retry (%d skipped because they opted out)",
				result.RetriedCount,
				result.TotalFailed,
				skipped,
			)
		}
	}

	return h.responseOK(c, message, fiber.Map{
		"retried_count": result.RetriedCount,
		"total_failed":  result.TotalFailed,
		"send":          result.Send,
	})
}

// CancelRecipient cancels one queued or scheduled recipient.
func (h *BulkCSVHandler) CancelRecipient(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	recipientID, err := uuid.Parse(c.Params("recipientID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	recipient, err := h.service.CancelRecipient(ctx, h.userIDFomContext(c), sendID, recipientID)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This recipient can no longer be cancelled. It may already have been sent.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot cancel send recipient")
	}
	return h.responseOK(c, "recipient cancelled", recipient)
}

// Pause stops new submissions for one send attempt.
func (h *BulkCSVHandler) Pause(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}

	// The API only accepts manual pauses from users. The supervisor pauses
	// with stalled/failures reasons internally.
	result, err := h.service.Pause(ctx, h.userIDFomContext(c), sendID, "manual")
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This send has already finished and cannot be stopped.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot pause send")
	}
	return h.responseOK(c, fmt.Sprintf("send paused with %d recipients remaining", result.Remaining), fiber.Map{
		"send":      result.Send,
		"remaining": result.Remaining,
		"paused":    result.Paused,
	})
}

// Resume continues a paused send attempt.
func (h *BulkCSVHandler) Resume(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}

	result, err := h.service.Resume(ctx, h.userIDFomContext(c), sendID)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This send has already finished and cannot be resumed.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot resume send")
	}
	return h.responseOK(c, fmt.Sprintf("send resumed with %d recipients remaining", result.Remaining), fiber.Map{
		"send":      result.Send,
		"remaining": result.Remaining,
		"requeued":  result.Requeued,
	})
}

// Cancel discards the recipients of a send that have not been sent yet.
func (h *BulkCSVHandler) Cancel(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	sendID, err := uuid.Parse(c.Params("sendID"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}

	result, err := h.service.Cancel(ctx, h.userIDFomContext(c), sendID)
	if err != nil {
		if stacktrace.GetCode(err) == repositories.ErrCodeConflict {
			return h.responseConflict(c, "This send has already finished and cannot be cancelled.")
		}
		return h.handleServiceError(c, ctxLogger, err, "cannot cancel send")
	}
	return h.responseOK(c, fmt.Sprintf("send cancelled, %d recipients discarded", result.Cancelled), fiber.Map{
		"send":      result.Send,
		"remaining": result.Remaining,
		"cancelled": result.Cancelled,
	})
}

// IndexOptOuts lists suppressed recipients.
func (h *BulkCSVHandler) IndexOptOuts(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	optOuts, err := h.service.ListOptOuts(ctx, h.userIDFomContext(c))
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot list opt-outs"))
		return h.responseInternalServerError(c)
	}
	return h.responseOK(c, fmt.Sprintf("fetched %d opt-outs", len(optOuts)), optOuts)
}

// StoreOptOut suppresses a recipient.
func (h *BulkCSVHandler) StoreOptOut(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	var request requests.BulkOptOut
	if err := c.Bind().Body(&request); err != nil {
		return h.responseBadRequest(c, err)
	}
	if request.Source == "" {
		request.Source = "manual"
	}
	optOut, validationErrors, err := h.service.AddOptOut(ctx, h.userIDFomContext(c), request.PhoneNumber, request.Reason, request.Source)
	if err != nil {
		ctxLogger.Error(stacktrace.Propagate(err, "cannot add opt-out"))
		return h.responseInternalServerError(c)
	}
	if len(validationErrors) > 0 {
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while adding opt-out")
	}
	return h.responseCreated(c, "Recipient suppressed successfully", optOut)
}

// DeleteOptOut removes a suppression.
func (h *BulkCSVHandler) DeleteOptOut(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	phoneNumber, err := url.PathUnescape(c.Params("phoneNumber"))
	if err != nil {
		return h.responseBadRequest(c, err)
	}
	phoneNumber = strings.TrimSpace(phoneNumber)
	if err := h.service.RemoveOptOut(ctx, h.userIDFomContext(c), phoneNumber); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot remove opt-out [%s]", phoneNumber))
		return h.responseBadRequest(c, err)
	}
	return h.responseOK(c, "Recipient unsuppressed successfully", fiber.Map{"phone_number": phoneNumber})
}

func (h *BulkCSVHandler) fileID(c fiber.Ctx) (uuid.UUID, bool) {
	fileID, err := uuid.Parse(c.Params("fileID"))
	if err != nil {
		return uuid.Nil, false
	}
	return fileID, true
}

func (h *BulkCSVHandler) handleServiceError(c fiber.Ctx, ctxLogger telemetry.Logger, err error, message string) error {
	switch stacktrace.GetCode(err) {
	case repositories.ErrCodeNotFound:
		return h.responseNotFound(c, "The requested CSV resource was not found.")
	case repositories.ErrCodeConflict:
		return h.responseConflict(c, "This file has been modified. Reload it and try again.")
	case repositories.ErrCodeDuplicateRecipient:
		return h.responseUnprocessableEntity(c, url.Values{
			"rows": {"Recipient ownership is out of date or the number is already used by another saved CSV file. Reload and try again."},
		}, "duplicate recipient")
	default:
		ctxLogger.Error(stacktrace.Propagate(err, "%s", message))
		return h.responseInternalServerError(c)
	}
}
