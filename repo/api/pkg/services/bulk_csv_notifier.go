package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/palantir/stacktrace"
	"gorm.io/gorm"
)

// BulkCSVNotifier sends pause/resume notifications to the workspace owner on
// Telegram. It is optional: when TELEGRAM_BOT_TOKEN is empty the constructor
// returns nil and the API still pauses sends, just without a notification.
type BulkCSVNotifier struct {
	logger     telemetry.Logger
	tracer     telemetry.Tracer
	db         *gorm.DB
	botToken   string
	miniAppURL string
	httpClient *http.Client
}

type telegramInlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type telegramInlineKeyboard struct {
	InlineKeyboard [][]telegramInlineButton `json:"inline_keyboard"`
}

type telegramSendMessage struct {
	ChatID                int64                     `json:"chat_id"`
	Text                  string                    `json:"text"`
	ParseMode             string                    `json:"parse_mode"`
	ReplyMarkup           *telegramInlineKeyboard   `json:"reply_markup,omitempty"`
	DisableWebPagePreview bool                      `json:"disable_web_page_preview,omitempty"`
}

// NewBulkCSVNotifier creates a notifier, or nil when Telegram is not configured.
func NewBulkCSVNotifier(logger telemetry.Logger, tracer telemetry.Tracer, db *gorm.DB) *BulkCSVNotifier {
	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" || db == nil {
		return nil
	}
	return &BulkCSVNotifier{
		logger:     logger.WithService(fmt.Sprintf("%T", &BulkCSVNotifier{})),
		tracer:     tracer,
		db:         db,
		botToken:   token,
		miniAppURL: strings.TrimRight(strings.TrimSpace(os.Getenv("MINIAPP_URL")), "/"),
		httpClient: &http.Client{Timeout: 8 * time.Second},
	}
}

// NotifyPaused sends one Telegram message with the remaining recipient count
// and a Resume button.
func (notifier *BulkCSVNotifier) NotifyPaused(ctx context.Context, send *entities.BulkCSVSend, fileName string, reason string) error {
	ctx, span, ctxLogger := notifier.tracer.StartWithLogger(ctx, notifier.logger)
	defer span.End()

	if send == nil {
		return nil
	}

	chatID, err := notifier.chatIDForUser(ctx, send.UserID)
	if err != nil {
		return notifier.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot resolve Telegram chat for user [%s]", send.UserID))
	}
	if chatID == 0 {
		ctxLogger.Info(fmt.Sprintf("no Telegram owner configured for user [%s]; skipping pause notification", send.UserID))
		return nil
	}

	displayName := strings.TrimSpace(fileName)
	if displayName == "" {
		displayName = "CSV send"
	}

	text := fmt.Sprintf(
		"<b>⏸ Bulk SMS paused</b>\n\n"+
			"File: <b>%s</b>\n"+
			"Reason: %s\n"+
			"Delivered: %d / %d\n"+
			"Remaining: <b>%d</b> numbers\n\n"+
			"Messages already handed to the phone may still arrive. Resume when the phone is ready.",
		html.EscapeString(displayName),
		html.EscapeString(pauseReasonText(reason)),
		send.Sent,
		send.Total,
		send.Remaining,
	)

	buttons := [][]telegramInlineButton{{
		{Text: "▶ Resume sending", CallbackData: "bulkresume:" + send.ID.String()},
	}}
	if notifier.miniAppURL != "" {
		buttons = append(buttons, []telegramInlineButton{{
			Text: "Open Mini App",
			URL:  notifier.miniAppURL + "/bulk-messages",
		}})
	}

	payload := telegramSendMessage{
		ChatID:      chatID,
		Text:        text,
		ParseMode:   "HTML",
		ReplyMarkup: &telegramInlineKeyboard{InlineKeyboard: buttons},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return notifier.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "cannot encode Telegram pause message"))
	}

	endpoint := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", notifier.botToken)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		request, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if reqErr != nil {
			return notifier.tracer.WrapErrorSpan(span, stacktrace.Propagate(reqErr, "cannot create Telegram request"))
		}
		request.Header.Set("Content-Type", "application/json")

		response, doErr := notifier.httpClient.Do(request)
		if doErr == nil {
			responseBody, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				ctxLogger.Info(fmt.Sprintf("sent pause notification for send [%s] to chat [%d]", send.ID, chatID))
				return nil
			}
			lastErr = fmt.Errorf("telegram returned %d: %s", response.StatusCode, strings.TrimSpace(string(responseBody)))
		} else {
			lastErr = doErr
		}

		if attempt < 3 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
	}

	return notifier.tracer.WrapErrorSpan(span, stacktrace.Propagate(lastErr, "cannot send Telegram pause notification for send [%s]", send.ID))
}

func (notifier *BulkCSVNotifier) chatIDForUser(ctx context.Context, userID entities.UserID) (int64, error) {
	var chatID int64
	err := notifier.db.WithContext(ctx).Raw(`
		SELECT w.owner_telegram_id
		FROM workspaces w
		WHERE w.httpsms_user_id = ?
		LIMIT 1`,
		userID,
	).Scan(&chatID).Error
	if err != nil {
		return 0, err
	}
	return chatID, nil
}

func pauseReasonText(reason string) string {
	switch reason {
	case "stalled":
		return "No delivery progress for 5 minutes (phone off, offline, or out of battery)"
	case "failures":
		return "Repeated failures — the phone may be out of balance or offline"
	default:
		return "Stopped by admin"
	}
}
