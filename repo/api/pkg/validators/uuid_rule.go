package validators

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/thedevsaddam/govalidator"
)

// uuidAnyRule accepts a UUID of any RFC-4122 version.
//
// govalidator's built-in "uuid" rule is version 4 only:
//
//	^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89aAbB][a-f0-9]{3}-[a-f0-9]{12}$
//
// Bulk CSV sends derive a version-5 UUID per recipient so that replaying the
// worker cannot submit the same recipient twice. The Android app picks a
// message up with GET /v1/messages/outstanding?message_id=<uuid> and reports
// the result to POST /v1/messages/<uuid>/events. With the version-4-only rule
// both were rejected with HTTP 422: the phone could never collect a bulk
// message, and if it had, its "sent" report would have been rejected too and
// the message would have expired and been sent a second time.
//
// The rule deliberately delegates to the same parser the handlers use
// (uuid.Parse via uuid.MustParse), so validation and consumption can never
// disagree about what is acceptable.
const uuidAnyRule = "uuidAny"

func init() {
	govalidator.AddCustomRule(uuidAnyRule, func(field string, rule string, message string, value interface{}) error {
		raw, ok := value.(string)
		if !ok {
			return fmt.Errorf("The %s field must contain a valid UUID", field)
		}
		if _, err := uuid.Parse(strings.TrimSpace(raw)); err != nil {
			return fmt.Errorf("The %s field must contain a valid UUID", field)
		}
		return nil
	})
}
