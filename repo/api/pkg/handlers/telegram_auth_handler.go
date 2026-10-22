package handlers

import (
	"errors"
	"fmt"
	"strings"

	"github.com/NdoleStudio/httpsms/pkg/services"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/gofiber/fiber/v3"
	"github.com/palantir/stacktrace"
)

// TelegramAuthHandler handles Telegram mini app authentication requests.
type TelegramAuthHandler struct {
	handler
	logger  telemetry.Logger
	tracer  telemetry.Tracer
	service *services.TelegramAuthService
}

// NewTelegramAuthHandler creates a new TelegramAuthHandler.
func NewTelegramAuthHandler(logger telemetry.Logger, tracer telemetry.Tracer, service *services.TelegramAuthService) *TelegramAuthHandler {
	return &TelegramAuthHandler{
		logger:  logger.WithService(fmt.Sprintf("%T", &TelegramAuthHandler{})),
		tracer:  tracer,
		service: service,
	}
}

// RegisterRoutes registers the Telegram mini app authentication routes.
func (h *TelegramAuthHandler) RegisterRoutes(router fiber.Router) {
	h.register(router, fiber.MethodPost, "/v1/auth/telegram", nil, h.Authenticate)
}

type telegramAuthRequest struct {
	InitData string `json:"init_data"`
}

// Authenticate exchanges verified Telegram init data for a Firebase custom token.
func (h *TelegramAuthHandler) Authenticate(c fiber.Ctx) error {
	ctx, span, ctxLogger := h.tracer.StartFromFiberCtxWithLogger(c, h.logger)
	defer span.End()

	var request telegramAuthRequest
	if err := c.Bind().Body(&request); err != nil {
		ctxLogger.Warn(stacktrace.Propagate(err, "cannot parse telegram auth request"))
		return h.responseBadRequest(c, errors.New("invalid request body"))
	}

	if strings.TrimSpace(request.InitData) == "" {
		return h.responseBadRequest(c, errors.New("init_data is required"))
	}

	result, err := h.service.Authenticate(ctx, request.InitData)
	if err != nil {
		return h.responseTelegramAuthError(c, err)
	}

	return h.responseOK(c, "telegram authentication successful", result)
}

func (h *TelegramAuthHandler) responseTelegramAuthError(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, services.ErrTelegramAuthNotConfigured):
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"status":  "error",
			"message": "Telegram mini app authentication is not configured",
		})
	case errors.Is(err, services.ErrTelegramUserNotAuthorized):
		return h.responseForbidden(c)
	case errors.Is(err, services.ErrTelegramInitDataMalformed):
		return h.responseBadRequest(c, errors.New("invalid telegram init data"))
	case errors.Is(err, services.ErrTelegramInitDataInvalid), errors.Is(err, services.ErrTelegramInitDataExpired):
		return h.responseUnauthorized(c)
	default:
		return h.responseInternalServerError(c)
	}
}
