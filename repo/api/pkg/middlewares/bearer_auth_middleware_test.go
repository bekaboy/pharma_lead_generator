package middlewares

import (
	"testing"

	"firebase.google.com/go/auth"
	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/stretchr/testify/assert"
)

func TestAuthContextFromToken_WithEmail(t *testing.T) {
	token := &auth.Token{Claims: map[string]interface{}{
		"user_id": "system-user-id",
		"email":   "admin@example.com",
	}}

	authUser, ok := authContextFromToken(token)

	assert.True(t, ok)
	assert.Equal(t, entities.UserID("system-user-id"), authUser.ID)
	assert.Equal(t, "admin@example.com", authUser.Email)
	assert.False(t, authUser.IsNoop())
}

func TestAuthContextFromToken_WithoutEmail(t *testing.T) {
	token := &auth.Token{Claims: map[string]interface{}{
		"user_id": "system-user-id",
	}}

	authUser, ok := authContextFromToken(token)

	assert.True(t, ok)
	assert.Equal(t, entities.UserID("system-user-id"), authUser.ID)
	assert.Empty(t, authUser.Email)
	assert.False(t, authUser.IsNoop())
}

func TestAuthContextFromToken_FallsBackToSubject(t *testing.T) {
	token := &auth.Token{Claims: map[string]interface{}{
		"sub": "system-user-id",
	}}

	authUser, ok := authContextFromToken(token)

	assert.True(t, ok)
	assert.Equal(t, entities.UserID("system-user-id"), authUser.ID)
}

func TestAuthContextFromToken_WithoutUserID(t *testing.T) {
	token := &auth.Token{Claims: map[string]interface{}{
		"email": "admin@example.com",
	}}

	_, ok := authContextFromToken(token)

	assert.False(t, ok)
}
