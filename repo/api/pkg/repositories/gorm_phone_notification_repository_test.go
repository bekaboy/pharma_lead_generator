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

func TestNextScheduledAt(t *testing.T) {
	base := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	last := func(offset time.Duration) *time.Time {
		value := base.Add(offset)
		return &value
	}

	tests := map[string]struct {
		desiredAt         time.Time
		lastScheduledAt   *time.Time
		messagesPerMinute uint
		expected          time.Time
	}{
		// No earlier notification means the desired time is allowed as is.
		"first notification in the slot": {
			desiredAt:         base,
			lastScheduledAt:   nil,
			messagesPerMinute: 60,
			expected:          base,
		},
		// The next message waits one interval behind the previous one.
		"spaced behind the previous notification": {
			desiredAt:         base,
			lastScheduledAt:   last(0),
			messagesPerMinute: 60,
			expected:          base.Add(time.Second),
		},
		// A gap larger than the interval is preserved, not compressed.
		"desired time already after the rate limit": {
			desiredAt:         base.Add(30 * time.Second),
			lastScheduledAt:   last(0),
			messagesPerMinute: 60,
			expected:          base.Add(30 * time.Second),
		},
		"rate limit scales with messages per minute": {
			desiredAt:         base,
			lastScheduledAt:   last(0),
			messagesPerMinute: 10,
			expected:          base.Add(6 * time.Second),
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.expected, nextScheduledAt(test.desiredAt, test.lastScheduledAt, test.messagesPerMinute))
		})
	}
}
