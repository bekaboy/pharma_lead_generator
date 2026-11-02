package handlers

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/requests"
	"github.com/NdoleStudio/httpsms/pkg/services"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/NdoleStudio/httpsms/pkg/validators"
	"github.com/davecgh/go-spew/spew"
	"github.com/gofiber/fiber/v3"
	"github.com/palantir/stacktrace"
)

// BulkMessageHandler handles bulk SMS http requests
type BulkMessageHandler struct {
	handler
	logger         telemetry.Logger
	tracer         telemetry.Tracer
	validator      *validators.BulkMessageHandlerValidator
	messageService *services.MessageService
	billingService *services.BillingService
	bulkCSVService *services.BulkCSVService
}

// NewBulkMessageHandler creates a new BulkMessageHandler
func NewBulkMessageHandler(
	logger telemetry.Logger,
	tracer telemetry.Tracer,
	validator *validators.BulkMessageHandlerValidator,
	billingService *services.BillingService,
	messageService *services.MessageService,
	bulkCSVService *services.BulkCSVService,
) (h *BulkMessageHandler) {
	return &BulkMessageHandler{
		logger:         logger.WithService(fmt.Sprintf("%T", h)),
		tracer:         tracer,
		validator:      validator,
		messageService: messageService,
		billingService: billingService,
		bulkCSVService: bulkCSVService,
	}
}

// RegisterRoutes registers the routes for the MessageHandler
func (h *BulkMessageHandler) RegisterRoutes(router fiber.Router, middlewares ...fiber.Handler) {
	h.register(router, fiber.MethodGet, "/v1/bulk-messages", middlewares, h.Index)
	h.register(router, fiber.MethodPost, "/v1/bulk-messages", middlewares, h.Store)
}

// Index fetches the bulk message order history.
// @Summary      List bulk message orders
// @Description  Fetches the last 10 bulk message order summaries for the authenticated user showing counts per status.
// @Security	 ApiKeyAuth
// @Tags         BulkSMS
// @Accept       json
// @Produce      json
// @Success      200 		{object}	responses.BulkMessagesResponse
// @Failure 	 401	    {object}	responses.Unauthorized
// @Failure      500		{object}	responses.InternalServerError
// @Router       /bulk-messages [get]
func (h *BulkMessageHandler) Index(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	orders, err := h.messageService.GetBulkMessages(ctx, h.userIDFomContext(c))
	if err != nil {
		msg := fmt.Sprintf("cannot fetch bulk messages for user [%s]", h.userIDFomContext(c))
		ctxLogger.Error(stacktrace.Propagate(err, msg))
		return h.responseInternalServerError(c)
	}

	return h.responseOK(c, fmt.Sprintf("fetched %d bulk %s", len(orders), h.pluralize("message", len(orders))), orders)
}

// Store sends bulk SMS messages from a CSV or Excel file.
// @Summary      Store bulk SMS file
// @Description  Sends bulk SMS messages to multiple users based on our [CSV template](https://httpsms.com/templates/httpsms-bulk.csv) or our [Excel template](https://httpsms.com/templates/httpsms-bulk.xlsx).
// @Security	 ApiKeyAuth
// @Tags         BulkSMS
// @Accept       multipart/form-data
// @Produce      json
// @Param        document	formData  	file   							true	"The Excel or CSV file containing the messages to be sent."
// @Success      202 		{object}	responses.NoContent
// @Failure      400		{object}	responses.BadRequest
// @Failure 	 401	    {object}	responses.Unauthorized
// @Failure      422		{object}	responses.UnprocessableEntity
// @Failure      500		{object}	responses.InternalServerError
// @Router       /bulk-messages [post]
func (h *BulkMessageHandler) Store(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	file, err := c.FormFile("document")
	if err != nil {
		msg := fmt.Sprintf("cannot fetch file with name [%s] from request", "document")
		ctxLogger.Warn(stacktrace.Propagate(err, msg))
		return h.responseBadRequest(c, err)
	}

	messages, userLocation, validationErrors := h.validator.ValidateStore(ctx, h.userIDFomContext(c), file)
	if len(validationErrors) != 0 {
		msg := fmt.Sprintf("validation errors [%s], while sending bulk sms from CSV file [%s] for [%s]", spew.Sdump(validationErrors), file.Filename, h.userIDFomContext(c))
		ctxLogger.Warn(stacktrace.NewError(msg))
		return h.responseUnprocessableEntity(c, validationErrors, "validation errors while sending bulk SMS")
	}

	phoneNumbers := make([]string, 0, len(messages))
	for _, message := range messages {
		phoneNumbers = append(phoneNumbers, message.ToPhoneNumber)
	}

	guard, err := h.bulkCSVService.GuardLegacyRecipients(ctx, h.userIDFomContext(c), phoneNumbers)
	if err != nil {
		msg := fmt.Sprintf("cannot check opt-outs and saved recipients for bulk upload [%s] for [%s]", file.Filename, h.userIDFomContext(c))
		ctxLogger.Error(stacktrace.Propagate(err, msg))
		return h.responseInternalServerError(c)
	}
	if errors := legacyClaimError(guard); errors != nil {
		return h.responseUnprocessableEntity(c, errors, "recipients are already claimed by a saved bulk file")
	}

	sendable := filterLegacyRecipients(messages, guard)
	if len(sendable) == 0 {
		errors := url.Values{}
		errors.Add("document", "Every recipient in this file has opted out of bulk messages.")
		return h.responseUnprocessableEntity(c, errors, "all recipients have opted out of bulk messages")
	}

	if msg := h.billingService.IsEntitledWithCount(ctx, h.userIDFomContext(c), uint(len(sendable))); msg != nil {
		ctxLogger.Warn(stacktrace.NewError(fmt.Sprintf("user with ID [%s] is not entitled to send [%d] messages", h.userIDFomContext(c), len(sendable))))
		return h.responsePaymentRequired(c, *msg)
	}

	requestID := h.generateRequestID(file.Filename)
	wg := sync.WaitGroup{}
	count := atomic.Int64{}

	// Compute per-phone index for rate-based dispatch delay
	phoneIndexCounter := make(map[string]int)

	for _, message := range sendable {
		wg.Add(1)
		var perPhoneIndex int
		if message.GetSendTime(userLocation) == nil {
			perPhoneIndex = phoneIndexCounter[message.FromPhoneNumber]
			phoneIndexCounter[message.FromPhoneNumber]++
		}

		go func(message *requests.BulkMessage, index int) {
			count.Add(1)
			_, sendErr := h.messageService.SendMessage(
				ctx,
				message.ToMessageSendParams(h.userIDFomContext(c), requestID, c.OriginalURL(), index, userLocation),
			)
			if sendErr != nil {
				count.Add(-1)
				msg := fmt.Sprintf("cannot send message with payload [%s] at index [%d]", spew.Sdump(message), index)
				ctxLogger.Error(stacktrace.Propagate(sendErr, msg))
			}
			wg.Done()
		}(message, perPhoneIndex)
	}

	wg.Wait()

	responseMessage := fmt.Sprintf("Added %d out of %d messages to the queue", count.Load(), len(messages))
	if len(guard.Suppressed) > 0 {
		verb := "were"
		if len(guard.Suppressed) == 1 {
			verb = "was"
		}
		responseMessage = fmt.Sprintf(
			"%s. %d opted-out %s %s skipped",
			responseMessage,
			len(guard.Suppressed),
			h.pluralize("recipient", len(guard.Suppressed)),
			verb,
		)
	}
	return h.responseAccepted(c, responseMessage)
}

func (h *BulkMessageHandler) generateRequestID(filename string) string {
	return fmt.Sprintf("bulk-%s-%s", encodeBase62(time.Now().UnixMilli()), truncateFilename(sanitizeFilename(filename), 32))
}

// filterLegacyRecipients removes messages whose recipient opted out of bulk
// messages. It returns the messages that may be sent in their original order.
func filterLegacyRecipients(messages []*requests.BulkMessage, guard *services.BulkRecipientGuard) []*requests.BulkMessage {
	suppressed := make(map[string]bool, len(guard.Suppressed))
	for _, number := range guard.Suppressed {
		suppressed[number] = true
	}

	sendable := make([]*requests.BulkMessage, 0, len(messages))
	for _, message := range messages {
		if suppressed[message.ToPhoneNumber] {
			continue
		}
		sendable = append(sendable, message)
	}
	return sendable
}

// legacyClaimError returns a validation error when any uploaded recipient is
// already owned by a saved bulk file. A claimed number cannot be sent from the
// legacy path because the saved file owns it.
func legacyClaimError(guard *services.BulkRecipientGuard) url.Values {
	if len(guard.Claimed) == 0 {
		return nil
	}

	claimed := make([]string, 0, len(guard.Claimed))
	fileNames := make(map[string]bool, len(guard.Claimed))
	for number, name := range guard.Claimed {
		claimed = append(claimed, number)
		fileNames[name] = true
	}
	sort.Strings(claimed)

	names := make([]string, 0, len(fileNames))
	for name := range fileNames {
		names = append(names, name)
	}
	sort.Strings(names)

	errors := url.Values{}
	errors.Add("document", fmt.Sprintf(
		"These recipients are already saved in [%s]: %s. Remove them from the uploaded file or delete the saved file before sending.",
		strings.Join(names, ", "),
		strings.Join(claimed, ", "),
	))
	return errors
}

func sanitizeFilename(filename string) string {
	return regexp.MustCompile(`[^a-zA-Z0-9.\-_: ]`).ReplaceAllString(filename, "")
}

func encodeBase62(n int64) string {
	const charset = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	if n == 0 {
		return "0"
	}
	result := make([]byte, 0, 8)
	for n > 0 {
		result = append(result, charset[n%62])
		n /= 62
	}
	// reverse
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}
	return string(result)
}

func truncateFilename(filename string, maxLen int) string {
	if len(filename) <= maxLen {
		return filename
	}
	ext := filepath.Ext(filename)
	name := filename[:len(filename)-len(ext)]
	available := maxLen - len(ext)
	if available <= 0 {
		return filename[:maxLen]
	}
	half := available / 2
	return name[:half] + name[len(name)-(available-half):] + ext
}
