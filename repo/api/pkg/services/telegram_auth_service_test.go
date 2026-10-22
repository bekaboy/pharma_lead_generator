package services

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testTelegramBotToken = "123456:test-bot-token"

func newTestTelegramAuthService(now time.Time, adminIDs ...int64) *TelegramAuthService {
	ids := make(map[int64]struct{}, len(adminIDs))
	for _, id := range adminIDs {
		ids[id] = struct{}{}
	}
	return &TelegramAuthService{
		botToken: testTelegramBotToken,
		adminIDs: ids,
		userID:   "system-user-id",
		now:      func() time.Time { return now },
	}
}

func signTelegramInitData(t *testing.T, values url.Values) string {
	t.Helper()

	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+"="+values.Get(key))
	}

	secretMAC := hmac.New(sha256.New, []byte("WebAppData"))
	secretMAC.Write([]byte(testTelegramBotToken))
	checkMAC := hmac.New(sha256.New, secretMAC.Sum(nil))
	checkMAC.Write([]byte(strings.Join(lines, "\n")))

	values.Set("hash", hex.EncodeToString(checkMAC.Sum(nil)))
	return values.Encode()
}

func validTelegramValues(now time.Time, userID int64) url.Values {
	return url.Values{
		"auth_date": {strconv.FormatInt(now.Unix(), 10)},
		"query_id":  {"AAHdF6IQAAAAAN0XohDhrOrc"},
		"user":      {`{"id":` + strconv.FormatInt(userID, 10) + `,"first_name":"Admin","username":"admin"}`},
	}
}

func TestTelegramAuthServiceVerifyInitData_Valid(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)

	user, err := service.VerifyInitData(signTelegramInitData(t, validTelegramValues(now, 933955823)))

	require.NoError(t, err)
	assert.Equal(t, int64(933955823), user.ID)
	assert.Equal(t, "admin", user.Username)
	assert.Equal(t, "Admin", user.FirstName)
}

func TestTelegramAuthServiceVerifyInitData_IncludesSignatureFieldInHash(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)
	values := validTelegramValues(now, 933955823)
	values.Set("signature", "test-signature")

	user, err := service.VerifyInitData(signTelegramInitData(t, values))

	require.NoError(t, err)
	assert.Equal(t, int64(933955823), user.ID)
}

func TestTelegramAuthServiceVerifyInitData_InvalidHash(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)
	initData := signTelegramInitData(t, validTelegramValues(now, 933955823))
	initData = strings.Replace(initData, "hash=", "hash=00", 1)

	_, err := service.VerifyInitData(initData)

	assert.ErrorIs(t, err, ErrTelegramInitDataInvalid)
}

func TestTelegramAuthServiceVerifyInitData_TamperedUser(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)
	initData := signTelegramInitData(t, validTelegramValues(now, 933955823))
	initData = strings.Replace(initData, "Admin", "Attacker", 1)

	_, err := service.VerifyInitData(initData)

	assert.ErrorIs(t, err, ErrTelegramInitDataInvalid)
}

func TestTelegramAuthServiceVerifyInitData_Expired(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)
	values := validTelegramValues(now.Add(-2*time.Hour), 933955823)

	_, err := service.VerifyInitData(signTelegramInitData(t, values))

	assert.ErrorIs(t, err, ErrTelegramInitDataExpired)
}

func TestTelegramAuthServiceVerifyInitData_FutureAuthDate(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)
	values := validTelegramValues(now.Add(10*time.Minute), 933955823)

	_, err := service.VerifyInitData(signTelegramInitData(t, values))

	assert.ErrorIs(t, err, ErrTelegramInitDataInvalid)
}

func TestTelegramAuthServiceVerifyInitData_NonAdmin(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)

	_, err := service.VerifyInitData(signTelegramInitData(t, validTelegramValues(now, 123456789)))

	assert.ErrorIs(t, err, ErrTelegramUserNotAuthorized)
}

func TestTelegramAuthServiceVerifyInitData_Malformed(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)

	tests := []string{
		"",
		"auth_date=1&user=%7B%7D",
		"hash=not-hex&auth_date=1&user=%7B%7D",
		"auth_date=1&auth_date=2&user=%7B%7D&hash=00",
	}
	for _, initData := range tests {
		_, err := service.VerifyInitData(initData)
		assert.ErrorIs(t, err, ErrTelegramInitDataMalformed)
	}

	values := validTelegramValues(now, 933955823)
	values.Set("auth_date", "not-a-number")
	_, err := service.VerifyInitData(signTelegramInitData(t, values))
	assert.ErrorIs(t, err, ErrTelegramInitDataMalformed)
}

func TestTelegramAuthServiceVerifyInitData_NotConfigured(t *testing.T) {
	now := time.Now().UTC()
	service := newTestTelegramAuthService(now, 933955823)
	service.botToken = ""

	_, err := service.VerifyInitData(signTelegramInitData(t, validTelegramValues(now, 933955823)))

	assert.ErrorIs(t, err, ErrTelegramAuthNotConfigured)
}

func TestParseTelegramAdminIDs(t *testing.T) {
	ids := parseTelegramAdminIDs(" 933955823, 42 ,invalid,")

	assert.Len(t, ids, 2)
	_, ok := ids[933955823]
	assert.True(t, ok)
	_, ok = ids[42]
	assert.True(t, ok)
}
