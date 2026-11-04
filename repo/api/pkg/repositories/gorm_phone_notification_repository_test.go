package repositories

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNotificationInterval(t *testing.T) {
	tests := map[string]struct {
		messagesPerMinute uint
		expected          time.Duration
	}{
		"one per minute":   {messagesPerMinute: 1, expected: time.Minute},
		"ten per minute":   {messagesPerMinute: 10, expected: 6 * time.Second},
		"sixty per minute": {messagesPerMinute: 60, expected: time.Second},
		// A phone configured above 60/min must still keep one second between
		// notifications instead of scheduling a whole batch at the same instant.
		"one hundred and twenty per minute": {messagesPerMinute: 120, expected: time.Second},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.expected, notificationInterval(test.messagesPerMinute))
		})
	}
}
