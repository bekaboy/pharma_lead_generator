package handlers

import (
	"testing"

	"github.com/NdoleStudio/httpsms/pkg/requests"
	"github.com/NdoleStudio/httpsms/pkg/services"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFilterLegacyRecipients_SkipsOptedOutNumbers(t *testing.T) {
	messages := []*requests.BulkMessage{
		{ToPhoneNumber: "+18005550100"},
		{ToPhoneNumber: "+18005550101"},
		{ToPhoneNumber: "+18005550102"},
	}
	guard := &services.BulkRecipientGuard{
		Suppressed: []string{"+18005550101"},
	}

	sendable := filterLegacyRecipients(messages, guard)

	require.Len(t, sendable, 2)
	assert.Equal(t, "+18005550100", sendable[0].ToPhoneNumber)
	assert.Equal(t, "+18005550102", sendable[1].ToPhoneNumber)
}

func TestFilterLegacyRecipients_AllOptedOutReturnsEmpty(t *testing.T) {
	messages := []*requests.BulkMessage{
		{ToPhoneNumber: "+18005550100"},
		{ToPhoneNumber: "+18005550101"},
	}
	guard := &services.BulkRecipientGuard{
		Suppressed: []string{"+18005550100", "+18005550101"},
	}

	assert.Empty(t, filterLegacyRecipients(messages, guard))
}

func TestLegacyClaimError_NoClaimsAllowsTheBatch(t *testing.T) {
	assert.Nil(t, legacyClaimError(&services.BulkRecipientGuard{Claimed: map[string]string{}}))
}

func TestLegacyClaimError_ReportsEveryClaimedNumberAndFile(t *testing.T) {
	guard := &services.BulkRecipientGuard{
		Claimed: map[string]string{
			"+18005550102": "2.csv",
			"+18005550101": "1.csv",
			"+18005550103": "1.csv",
		},
	}

	errors := legacyClaimError(guard)
	require.NotNil(t, errors)

	assert.Equal(t,
		"These recipients are already saved in [1.csv, 2.csv]: +18005550101, +18005550102, +18005550103. Remove them from the uploaded file or delete the saved file before sending.",
		errors.Get("document"),
	)
}
