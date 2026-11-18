package services

import (
	"context"
	"testing"
	"time"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/NdoleStudio/httpsms/pkg/repositories"
	"github.com/google/uuid"
	"github.com/palantir/stacktrace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cancelRepositoryStub implements only the calls made by Cancel. Every other
// method panics through the embedded nil interface, which keeps the stub
// focused on the behaviour under test.
type cancelRepositoryStub struct {
	repositories.BulkCSVRepository

	send       *entities.BulkCSVSend
	secondSend *entities.BulkCSVSend
	cancelled  *entities.BulkCSVSend
	refreshed  *entities.BulkCSVSend
	recipients []entities.BulkCSVSendRecipient

	loadSendCalls       int
	cancelSendCalls     int
	cancelRecipientCall int
	refreshCalls        int
	updateFileStatus    string
}

func (stub *cancelRepositoryStub) LoadSend(_ context.Context, _ entities.UserID, _ uuid.UUID) (*entities.BulkCSVSend, error) {
	stub.loadSendCalls++
	if stub.loadSendCalls > 1 && stub.secondSend != nil {
		return stub.secondSend, nil
	}
	return stub.send, nil
}

func (stub *cancelRepositoryStub) CancelSend(_ context.Context, _ entities.UserID, _ uuid.UUID, _ time.Time) (*entities.BulkCSVSend, error) {
	stub.cancelSendCalls++
	return stub.cancelled, nil
}

func (stub *cancelRepositoryStub) CancelSendRecipients(_ context.Context, _ entities.UserID, _ uuid.UUID, _ time.Time) ([]entities.BulkCSVSendRecipient, error) {
	stub.cancelRecipientCall++
	return stub.recipients, nil
}

func (stub *cancelRepositoryStub) RefreshSendCounts(_ context.Context, _ uuid.UUID, _ time.Time) (*entities.BulkCSVSend, error) {
	stub.refreshCalls++
	return stub.refreshed, nil
}

func (stub *cancelRepositoryStub) UpdateFileMeta(_ context.Context, _ entities.UserID, _ uuid.UUID, status string, _ *time.Time) error {
	stub.updateFileStatus = status
	return nil
}

func newCancelTestSend(status string) *entities.BulkCSVSend {
	return &entities.BulkCSVSend{
		ID:        uuid.MustParse("f33d686f-fa6a-4327-b0ea-5bf2f3258333"),
		FileID:    uuid.MustParse("0b8a2e9e-9f14-4c56-bec9-9d0c7a6fafc8"),
		UserID:    "user-id",
		Status:    status,
		Remaining: 3,
	}
}

func TestCancel_DiscardsRemainingRecipientsAndFreesFile(t *testing.T) {
	paused := newCancelTestSend(entities.BulkCSVSendStatusPaused)
	cancelled := newCancelTestSend(entities.BulkCSVSendStatusCancelled)
	cancelled.Remaining = 0
	refreshed := newCancelTestSend(entities.BulkCSVSendStatusCancelled)
	refreshed.Remaining = 0

	recipients := []entities.BulkCSVSendRecipient{
		{ID: uuid.New(), Status: entities.BulkCSVRecipientStatusCancelled},
		{ID: uuid.New(), Status: entities.BulkCSVRecipientStatusCancelled},
		{ID: uuid.New(), Status: entities.BulkCSVRecipientStatusCancelled},
	}
	repository := &cancelRepositoryStub{
		send:       paused,
		cancelled:  cancelled,
		refreshed:  refreshed,
		recipients: recipients,
	}

	result, err := newGuardTestService(repository).Cancel(context.Background(), "user-id", paused.ID)
	require.NoError(t, err)

	assert.Equal(t, int64(3), result.Cancelled)
	assert.Equal(t, 0, result.Remaining)
	assert.Equal(t, entities.BulkCSVSendStatusCancelled, result.Send.Status)

	assert.Equal(t, 1, repository.cancelSendCalls)
	assert.Equal(t, 1, repository.cancelRecipientCall)
	assert.Equal(t, 1, repository.refreshCalls)
	assert.Equal(t, entities.BulkCSVStatusReady, repository.updateFileStatus)
}

func TestCancel_RejectsFinishedSend(t *testing.T) {
	for _, status := range []string{
		entities.BulkCSVSendStatusCompleted,
		entities.BulkCSVSendStatusPartial,
		entities.BulkCSVSendStatusFailed,
	} {
		t.Run(status, func(t *testing.T) {
			repository := &cancelRepositoryStub{send: newCancelTestSend(status)}

			_, err := newGuardTestService(repository).Cancel(context.Background(), "user-id", repository.send.ID)
			require.Error(t, err)
			assert.Equal(t, repositories.ErrCodeConflict, stacktrace.GetCode(err))
			assert.Zero(t, repository.cancelSendCalls)
			assert.Zero(t, repository.cancelRecipientCall)
			assert.Zero(t, repository.updateFileStatus)
		})
	}
}

func TestCancel_IsIdempotent(t *testing.T) {
	repository := &cancelRepositoryStub{
		send: newCancelTestSend(entities.BulkCSVSendStatusCancelled),
	}

	result, err := newGuardTestService(repository).Cancel(context.Background(), "user-id", repository.send.ID)
	require.NoError(t, err)

	assert.Equal(t, entities.BulkCSVSendStatusCancelled, result.Send.Status)
	assert.Zero(t, repository.cancelSendCalls)
	assert.Zero(t, repository.cancelRecipientCall)
	assert.Zero(t, repository.refreshCalls)
}

func TestCancel_LosingTheRaceToAFinishedSendIsAConflict(t *testing.T) {
	paused := newCancelTestSend(entities.BulkCSVSendStatusPaused)
	// Between the load and the atomic update another worker completed the send.
	repository := &cancelRepositoryStub{
		send:       paused,
		secondSend: newCancelTestSend(entities.BulkCSVSendStatusCompleted),
	}

	_, err := newGuardTestService(repository).Cancel(context.Background(), "user-id", paused.ID)
	require.Error(t, err)
	assert.Equal(t, repositories.ErrCodeConflict, stacktrace.GetCode(err))
	assert.Equal(t, 1, repository.cancelSendCalls)
	assert.Zero(t, repository.cancelRecipientCall)
}
