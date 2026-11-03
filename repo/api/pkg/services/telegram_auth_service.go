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
	"gorm.io/gorm"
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
	// db resolves a Telegram id to the httpSMS user that owns that workspace.
	// It may be nil in tests, in which case only the env fallback applies.
	db       *gorm.DB
	botToken string
	adminIDs map[int64]struct{}
	// userID is the fallback account for ids listed in ADMIN_TELEGRAM_IDS. It
	// keeps the very first boot working before the staff table has a row.
	userID entities.UserID
	now    func() time.Time
}

// NewTelegramAuthService creates a new TelegramAuthService.
func NewTelegramAuthService(logger telemetry.Logger, tracer telemetry.Tracer, authClient *auth.Client, db *gorm.DB) *TelegramAuthService {
	return &TelegramAuthService{
		logger:     logger.WithService(fmt.Sprintf("%T", &TelegramAuthService{})),
		tracer:     tracer,
		authClient: authClient,
		db:         db,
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

// Authenticate verifies Telegram init data and returns a Firebase custom token for the caller's own workspace account.
func (service *TelegramAuthService) Authenticate(ctx context.Context, initData string) (*TelegramAuthResult, error) {
	ctx, span, ctxLogger := service.tracer.StartWithLogger(ctx, service.logger)
	defer span.End()

	telegramUser, userID, err := service.verify(ctx, initData)
	if err != nil {
		return nil, service.tracer.WrapErrorSpan(span, err)
	}

	if service.authClient == nil {
		return nil, service.tracer.WrapErrorSpan(span, ErrTelegramAuthNotConfigured)
	}

	token, err := service.authClient.CustomToken(ctx, string(userID))
	if err != nil {
		msg := fmt.Sprintf("cannot create firebase custom token for Telegram user [%d]", telegramUser.ID)
		return nil, service.tracer.WrapErrorSpan(span, stacktrace.Propagate(err, "%s", msg))
	}

	ctxLogger.Info(fmt.Sprintf("authenticated Telegram mini app user [%d] as [%s]", telegramUser.ID, userID))

	return &TelegramAuthResult{
		Token:          token,
		UserID:         userID,
		TelegramUserID: telegramUser.ID,
	}, nil
}

// VerifyInitData validates Telegram WebApp init data and returns the Telegram user.
func (service *TelegramAuthService) VerifyInitData(initData string) (*TelegramUser, error) {
	user, _, err := service.verify(context.Background(), initData)
	return user, err
}

// verify validates the init data and resolves the httpSMS account it may act as.
func (service *TelegramAuthService) verify(ctx context.Context, initData string) (*TelegramUser, entities.UserID, error) {
	telegramUser, err := service.verifySignature(initData)
	if err != nil {
		return nil, "", err
	}

	userID, ok := service.accountFor(ctx, telegramUser.ID)
	if !ok {
		return nil, "", ErrTelegramUserNotAuthorized
	}
	return telegramUser, userID, nil
}

// accountFor maps a Telegram id to the httpSMS user of the workspace it belongs
// to. Each admin therefore signs in as their own account and the dashboard
// shows only their data.
//
// The staff row is authoritative. An id in ADMIN_TELEGRAM_IDS falls back to
// TELEGRAM_MINIAPP_USER_ID so the first boot, before the staff table exists,
// still works.
func (service *TelegramAuthService) accountFor(ctx context.Context, telegramID int64) (entities.UserID, bool) {
	if service.db != nil {
		var userID string
		err := service.db.WithContext(ctx).Raw(`
			SELECT w.httpsms_user_id
			  FROM staff s
			  JOIN workspaces w ON w.id = s.workspace_id
			 WHERE s.telegram_id = ? AND s.active = true AND s.role = 'admin'
			 LIMIT 1
		`, telegramID).Scan(&userID).Error
		if err != nil {
			// A lookup failure must not fall through to the shared fallback
			// account: that would hand one admin another admin's data.
			service.logger.Error(err)
			return "", false
		}
		if userID != "" {
			var count int64
			if err := service.db.WithContext(ctx).Table("users").Where("id = ?", userID).Count(&count).Error; err != nil {
				service.logger.Error(err)
				return "", false
			}
			if count == 0 {
				service.logger.Error(fmt.Errorf("workspace account [%s] for Telegram user [%d] has no httpSMS user row", userID, telegramID))
				return "", false
			}
			return entities.UserID(userID), true
		}
	}

	if _, ok := service.adminIDs[telegramID]; ok && service.userID != "" {
		return service.userID, true
	}
	return "", false
}

// verifySignature validates Telegram WebApp init data and returns the Telegram user.
func (service *TelegramAuthService) verifySignature(initData string) (*TelegramUser, error) {
	if service.botToken == "" || service.userID == "" {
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

	return &telegramUser, nil
}
