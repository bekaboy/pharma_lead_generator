package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"firebase.google.com/go/auth"
	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/palantir/stacktrace"
)

var (
	// ErrTelegramAuthNotConfigured is returned when the mini app auth settings are missing.
	ErrTelegramAuthNotConfigured = errors.New("telegram mini app authentication is not configured")
	// ErrTelegramInitDataMalformed is returned when Telegram init data cannot be parsed.
	ErrTelegramInitDataMalformed = errors.New("telegram init data is malformed")
	// ErrTelegramInitDataInvalid is returned when the Telegram init data signature is invalid.
	ErrTelegramInitDataInvalid = errors.New("telegram init data signature is invalid")
	// ErrTelegramInitDataExpired is returned when the Telegram init data is too old.
	ErrTelegramInitDataExpired = errors.New("telegram init data has expired")
	// ErrTelegramUserNotAuthorized is returned when the Telegram user is not an admin.
	ErrTelegramUserNotAuthorized = errors.New("telegram user is not authorized")
)

const (
	telegramInitDataMaxAge     = time.Hour
	telegramInitDataClockSkew  = 5 * time.Minute
	defaultTelegramMiniAppUser = "system-user-id"
)

// TelegramUser is the subset of the Telegram WebApp user object used by the API.
type TelegramUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

// TelegramAuthResult is returned after a successful Telegram mini app login.
type TelegramAuthResult struct {
	Token          string          `json:"token"`
	UserID         entities.UserID `json:"user_id"`
	TelegramUserID int64           `json:"telegram_user_id"`
}

// TelegramAuthService authenticates Telegram mini app users and mints Firebase custom tokens.
type TelegramAuthService struct {
	service
	logger     telemetry.Logger
	tracer     telemetry.Tracer
	authClient *auth.Client
	botToken   string
	adminIDs   map[int64]struct{}
	userID     entities.UserID
	now        func() time.Time
}

// NewTelegramAuthService creates a new TelegramAuthService.
func NewTelegramAuthService(logger telemetry.Logger, tracer telemetry.Tracer, authClient *auth.Client) *TelegramAuthService {
	return &TelegramAuthService{
		logger:     logger.WithService(fmt.Sprintf("%T", &TelegramAuthService{})),
		tracer:     tracer,
		authClient: authClient,
		botToken:   strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
		adminIDs:   parseTelegramAdminIDs(os.Getenv("ADMIN_TELEGRAM_IDS")),
		userID:     entities.UserID(telegramEnvWithDefault("TELEGRAM_MINIAPP_USER_ID", defaultTelegramMiniAppUser)),
		now:        time.Now,
	}
}

func telegramEnvWithDefault(key, defaultValue string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return defaultValue
}

func parseTelegramAdminIDs(value string) map[int64]struct{} {
	ids := make(map[int64]struct{})
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			continue
		}
		ids[id] = struct{}{}
	}
	return ids
}

// Authenticate verifies Telegram init data and returns a Firebase custom token for the configured user.
func (service *TelegramAuthService) Authenticate(ctx context.Context, initData string) (*TelegramAuthResult, error) {
	ctx, span, ctxLogger := service.tracer.StartWithLogger(ctx, service.logger)
	defer span.End()

	telegramUser, err := service.VerifyInitData(initData)
	if err != nil {
		return nil, service.tracer.WrapErrorSpan(span, err)
	}

	if service.authClient == nil {
		return nil, service.tracer.WrapErrorSpan(span, ErrTelegramAuthNotConfigured)
	}

	token, err := service.authClient.CustomToken(ctx, string(service.userID))
	if err != nil {
		msg := fmt.Sprintf("cannot create firebase custom token for Telegram user [%d]", telegramUser.ID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "%s", msg))
	}

	ctxLogger.Info(fmt.Sprintf("authenticated Telegram mini app user [%d] as [%s]", telegramUser.ID, service.userID))

	return &TelegramAuthResult{
		Token:          token,
		UserID:         service.userID,
		TelegramUserID: telegramUser.ID,
	}, nil
}

// VerifyInitData validates Telegram WebApp init data and returns the Telegram user.
func (service *TelegramAuthService) VerifyInitData(initData string) (*TelegramUser, error) {
	if service.botToken == "" || len(service.adminIDs) == 0 || service.userID == "" {
		return nil, ErrTelegramAuthNotConfigured
	}

	values, err := url.ParseQuery(strings.TrimSpace(initData))
	if err != nil {
		return nil, ErrTelegramInitDataMalformed
	}

	providedHash := values.Get("hash")
	if providedHash == "" {
		return nil, ErrTelegramInitDataMalformed
	}

	keys := make([]string, 0, len(values))
	for key, value := range values {
		if key == "" || len(value) != 1 {
			return nil, ErrTelegramInitDataMalformed
		}
		if key == "hash" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	dataCheckString := make([]string, 0, len(keys))
	for _, key := range keys {
		dataCheckString = append(dataCheckString, fmt.Sprintf("%s=%s", key, values.Get(key)))
	}

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	secretMAC.Write([]byte(service.botToken))
	checkMAC := hmac.New(sha256.New, secretMAC.Sum(nil))
	checkMAC.Write([]byte(strings.Join(dataCheckString, "\n")))

	providedHashBytes, err := hex.DecodeString(providedHash)
	if err != nil {
		return nil, ErrTelegramInitDataMalformed
	}
	if !hmac.Equal(checkMAC.Sum(nil), providedHashBytes) {
		return nil, ErrTelegramInitDataInvalid
	}

	authDate, err := strconv.ParseInt(values.Get("auth_date"), 10, 64)
	if err != nil {
		return nil, ErrTelegramInitDataMalformed
	}
	authTime := time.Unix(authDate, 0)
	now := service.now()
	if authTime.After(now.Add(telegramInitDataClockSkew)) {
		return nil, ErrTelegramInitDataInvalid
	}
	if now.Sub(authTime) > telegramInitDataMaxAge {
		return nil, ErrTelegramInitDataExpired
	}

	var telegramUser TelegramUser
	if err := json.Unmarshal([]byte(values.Get("user")), &telegramUser); err != nil || telegramUser.ID == 0 {
		return nil, ErrTelegramInitDataMalformed
	}

	if _, ok := service.adminIDs[telegramUser.ID]; !ok {
		return nil, ErrTelegramUserNotAuthorized
	}

	return &telegramUser, nil
}
