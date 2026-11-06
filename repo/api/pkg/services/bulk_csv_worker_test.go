package services

import (
	"testing"

	"github.com/NdoleStudio/httpsms/pkg/entities"
	"github.com/google/uuid"
)

// The bulk worker must derive one stable id per recipient and generation,
// because SendMessageIdempotent uses it to avoid inserting the same recipient
// twice when the worker is replayed.
//
// That id is version 5. The validators package accepts any RFC-4122 version
// (see TestValidateMessageOutstandingAcceptsEveryUUIDVersion); if this ever
// starts producing something else, this test is the early warning that the
// generator and the validator have drifted apart again.
func TestBulkRecipientMessageIDIsDeterministicVersion5(t *testing.T) {
	recipient := &entities.BulkCSVSendRecipient{
		SendID:     uuid.MustParse("f33d686f-fa6a-4327-b0ea-5bf2f3258333"),
		Position:   7,
		Generation: 0,
	}

	first := bulkCSVRecipientMessageID(recipient)
	if second := bulkCSVRecipientMessageID(recipient); second != first {
		t.Fatalf("the message id is not stable across replays: %s then %s", first, second)
	}

	if got := first.Version(); got != 5 {
		t.Fatalf("bulk message ids are version %d, want 5", got)
	}

	// A new generation is a new message, otherwise a retry would resolve to the
	// old, already-expired message through SendMessageIdempotent.
	recipient.Generation = 1
	if next := bulkCSVRecipientMessageID(recipient); next == first {
		t.Fatal("incrementing the generation must produce a new message id")
	}
}
