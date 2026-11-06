package validators

import (
	"context"
	"testing"

	"github.com/NdoleStudio/httpsms/pkg/requests"
)

// The Android app collects a message with GET /v1/messages/outstanding and
// reports the result to POST /v1/messages/<id>/events. Both validated the id
// with govalidator's built-in "uuid" rule, whose regex hard-codes version 4.
// Bulk CSV sends derive version-5 ids, so every pickup and every status report
// was answered with HTTP 422. On 2026-11-06 that silently lost 750 messages:
// they were queued, notified five times each, and never handed to a phone.
//
// These pin the acceptance set to "any RFC-4122 UUID" so the two halves of a
// bulk send cannot disagree about what a valid message id is again.

const (
	uuidV3 = "6fa459ea-ee8a-3ca4-894e-db77e160355e"
	uuidV4 = "32343a19-da5e-4b1b-a767-3298a73703cb"
	// uuidV5 is a real message id from the failed bulk send on 2026-11-06.
	uuidV5 = "4974155b-a4ce-522b-b552-acc0120aad35"
)

func TestValidateMessageOutstandingAcceptsEveryUUIDVersion(t *testing.T) {
	validator := new(MessageHandlerValidator)

	for _, id := range []string{uuidV3, uuidV4, uuidV5} {
		errors := validator.ValidateMessageOutstanding(context.Background(), requests.MessageOutstanding{MessageID: id})
		if len(errors) != 0 {
			t.Errorf("message_id %q was rejected; the phone cannot collect this message: %v", id, errors)
		}
	}

	for _, id := range []string{"", "   ", "not-a-uuid", uuidV5 + "f"} {
		if errors := validator.ValidateMessageOutstanding(context.Background(), requests.MessageOutstanding{MessageID: id}); len(errors) == 0 {
			t.Errorf("message_id %q must be rejected", id)
		}
	}
}

// If this path regresses, a message that was actually sent is reported as
// nothing at all: it stays "sending", expires, is re-notified, and the phone
// sends it a second time. A duplicate SMS is worse than the original outage.
func TestValidateMessageEventAcceptsVersion5(t *testing.T) {
	validator := new(MessageHandlerValidator)

	errors := validator.ValidateMessageEvent(context.Background(), requests.MessageEvent{
		EventName: "SENT",
		MessageID: uuidV5,
	})
	if len(errors) != 0 {
		t.Fatalf("a version-5 message id was rejected on the status-report path: %v", errors)
	}
}

// ValidateUUID guards GET, DELETE and POST /retry on /v1/messages/:messageID,
// so a version-5 message was also impossible to retry from the bot or the
// mini app.
func TestValidateUUIDAcceptsEveryUUIDVersion(t *testing.T) {
	v := new(validator)

	for _, id := range []string{uuidV3, uuidV4, uuidV5} {
		if errors := v.ValidateUUID(id, "messageID"); len(errors) != 0 {
			t.Errorf("messageID %q was rejected: %v", id, errors)
		}
	}

	if errors := v.ValidateUUID("not-a-uuid", "messageID"); len(errors) == 0 {
		t.Error("a non-UUID must still be rejected")
	}
}
