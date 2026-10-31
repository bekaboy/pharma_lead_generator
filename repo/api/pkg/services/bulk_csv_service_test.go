package services

import (
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalCSVHeader(t *testing.T) {
	tests := map[string]string{
		"FromPhoneNumber":          "sender",
		" sender ":                 "sender",
		"ToPhoneNumber":            "phone",
		"recipient":                "phone",
		"Message":                  "content",
		"SendTime(optional)":       "send_time",
		"AttachmentURLs":           "attachments",
		"AttachmentURLs(optional)": "attachments",
		"custom_field":             "",
		"":                         "",
	}
	for header, expected := range tests {
		assert.Equal(t, expected, canonicalCSVHeader(header), "header %q", header)
	}
}

func TestIsOptOutKeyword(t *testing.T) {
	positives := []string{
		"STOP",
		" stop ",
		"STOP.",
		"STOPALL",
		"unsubscribe",
		"OPT OUT",
		"opt   out!",
		"CANCEL",
		"end",
		"Quit",
		"remove",
	}
	for _, content := range positives {
		assert.True(t, IsOptOutKeyword(content), "expected %q to be an opt-out", content)
	}

	negatives := []string{
		"",
		"stopwatch",
		"unstoppable",
		"please stop",
		"stop by later",
		"I want to unsubscribe from marketing emails",
		"cancel my order",
	}
	for _, content := range negatives {
		assert.False(t, IsOptOutKeyword(content), "expected %q not to be an opt-out", content)
	}
}

func TestParseBulkCSV(t *testing.T) {
	content := []byte("\xEF\xBB\xBFToPhoneNumber,FromPhoneNumber,Content,SendTime(optional),Custom\r\n" +
		"+18005550100,+18005550199,\"Hello, Alice\",2026-10-24T09:00:00Z,alpha\r\n" +
		"+18005550101,+18005550199,\"Line one\nLine two\",,\r\n" +
		",,,,\r\n")

	headers, rows, err := parseBulkCSV(content)
	require.NoError(t, err)
	assert.Equal(t, []string{"ToPhoneNumber", "FromPhoneNumber", "Content", "SendTime(optional)", "Custom"}, headers)
	require.Len(t, rows, 2)

	assert.Equal(t, "+18005550100", rows[0].phoneNumber)
	assert.Equal(t, "+18005550199", rows[0].sender)
	assert.Equal(t, "Hello, Alice", rows[0].content)
	assert.Equal(t, "2026-10-24T09:00:00Z", rows[0].sendTime)
	assert.Equal(t, map[string]string{"Custom": "alpha"}, rows[0].extra)
	assert.Equal(t, 2, rows[0].originalRowNumber)

	assert.Equal(t, "Line one\nLine two", rows[1].content)
	assert.Equal(t, 3, rows[1].originalRowNumber)
}

func TestParseBulkCSVShortRowDoesNotPanic(t *testing.T) {
	content := []byte("FromPhoneNumber,ToPhoneNumber,Content,SendTime,AttachmentURLs\n+18005550199\n")
	_, rows, err := parseBulkCSV(content)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].phoneNumber)
	assert.Equal(t, "+18005550199", rows[0].sender)
}

func TestParseBulkCSVRequiresPhoneColumn(t *testing.T) {
	_, _, err := parseBulkCSV([]byte("FromPhoneNumber,Content\n+18005550199,hello\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ToPhoneNumber")
}

func TestParseBulkCSVEmptyFile(t *testing.T) {
	_, _, err := parseBulkCSV(nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")
}

func TestNormalizePhoneNumber(t *testing.T) {
	number, err := normalizePhoneNumber(" +1 (800) 555-0100 ")
	require.NoError(t, err)
	assert.Equal(t, "+18005550100", number)

	_, err = normalizePhoneNumber("12345")
	require.Error(t, err)

	for _, input := range []string{"251911234567", "+251911234567", "0911234567", "911234567", "00251911234567"} {
		number, err = normalizePhoneNumber(input)
		require.NoError(t, err, input)
		assert.Equal(t, "+251911234567", number, input)
	}
}

func TestParseSendTime(t *testing.T) {
	parsed := parseSendTime("2026-10-24T09:00:00+03:00", nil)
	require.NotNil(t, parsed)
	assert.Equal(t, "2026-10-24T06:00:00Z", parsed.UTC().Format("2006-01-02T15:04:05Z"))

	assert.Nil(t, parseSendTime("not-a-date", nil))
}

func TestCommonContent(t *testing.T) {
	assert.Equal(t, "hello", commonContent([]parsedCSVRow{{content: "hello"}, {content: " hello "}}))
	assert.Empty(t, commonContent([]parsedCSVRow{{content: "hello"}, {content: "world"}}))
	assert.Empty(t, commonContent([]parsedCSVRow{{content: ""}, {content: ""}}))
}

func TestNormalizeContactInputs(t *testing.T) {
	unique, invalid, duplicates := normalizeContactInputs([]string{
		"+251911234567", "0911234567", "251911234567", "+251911223344", "not-a-number",
	})
	require.Len(t, unique, 2)
	assert.Equal(t, []string{"+251911234567", "+251911223344"}, unique)
	require.Len(t, invalid, 1)
	assert.Equal(t, "not-a-number", invalid[0].Value)
	assert.NotEmpty(t, invalid[0].Reason)
	assert.Equal(t, 2, duplicates)
}

func TestSummaryColumnsUsesOriginalHeaderSpelling(t *testing.T) {
	contact, content := summaryColumns([]string{"FromPhoneNumber", "ToPhoneNumber", "Message", "Custom"})
	assert.Equal(t, "ToPhoneNumber", contact)
	assert.Equal(t, "Message", content)

	contact, content = summaryColumns([]string{"phone", "content"})
	assert.Equal(t, "phone", contact)
	assert.Equal(t, "content", content)

	contact, content = summaryColumns([]string{"Custom"})
	assert.Empty(t, contact)
	assert.Empty(t, content)
}

func TestPreviewTextIsRuneSafe(t *testing.T) {
	assert.Equal(t, "hello", previewText("hello", 200))
	assert.Equal(t, "abc", previewText("abcdef", 3))

	value := "abc" + "é" + "def"
	got := previewText(value, 4)
	assert.Equal(t, "abc", got)
	assert.True(t, utf8.ValidString(got))
}
