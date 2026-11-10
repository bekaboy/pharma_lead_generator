package services

import (
	"context"
	"errors"
	"testing"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/NdoleStudio/httpsms/pkg/telemetry"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// guardRepositoryStub implements only the two lookups used by
// GuardLegacyRecipients. Every other method panics through the embedded nil
// interface, which keeps the stub focused on the behaviour under test.
type guardRepositoryStub struct {
	repositories.BulkCSVRepository
	optOuts        map[string]bool
	owners         map[string]string
	optOutSetCalls int
	err            error
}

func (stub *guardRepositoryStub) OptOutSet(_ context.Context, _ entities.UserID, _ []string) (map[string]bool, error) {
	stub.optOutSetCalls++
	if stub.err != nil {
		return nil, stub.err
	}
	return stub.optOuts, nil
}

func (stub *guardRepositoryStub) RecipientOwners(_ context.Context, _ entities.UserID, phoneNumbers []string, _ uuid.UUID) (map[string]string, error) {
	if stub.err != nil {
		return nil, stub.err
	}
	owners := make(map[string]string)
	for _, number := range phoneNumbers {
		if name, ok := stub.owners[number]; ok {
			owners[number] = name
		}
	}
	return owners, nil
}

func newGuardTestService(repository repositories.BulkCSVRepository) *BulkCSVService {
	logger := &noopLogger{}
	return NewBulkCSVService(logger, telemetry.NewOtelLogger("test", logger), repository, nil, nil, nil, nil, nil)
}

func TestGuardLegacyRecipients_SkipsOptOutsAndReportsClaims(t *testing.T) {
	repository := &guardRepositoryStub{
		optOuts: map[string]bool{"+18005550101": true},
		owners:  map[string]string{"+18005550102": "1.csv"},
	}
	service := newGuardTestService(repository)

	guard, err := service.GuardLegacyRecipients(context.Background(), "user-id", []string{
		"+18005550100",
		"+18005550101",
		" +18005550101 ",
		"",
		"+18005550102",
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"+18005550101"}, guard.Suppressed)
	assert.Equal(t, map[string]string{"+18005550102": "1.csv"}, guard.Claimed)
}

func TestGuardLegacyRecipients_NoRecipientsDoesNotQuery(t *testing.T) {
	repository := &guardRepositoryStub{}
	service := newGuardTestService(repository)

	guard, err := service.GuardLegacyRecipients(context.Background(), "user-id", []string{"", "  "})
	require.NoError(t, err)

	assert.Empty(t, guard.Suppressed)
	assert.Empty(t, guard.Claimed)
	assert.Zero(t, repository.optOutSetCalls)
}

func TestGuardLegacyRecipients_PropagatesRepositoryError(t *testing.T) {
	service := newGuardTestService(&guardRepositoryStub{err: errors.New("database unavailable")})

	guard, err := service.GuardLegacyRecipients(context.Background(), "user-id", []string{"+18005550100"})
	require.Error(t, err)
	assert.Nil(t, guard)
}
