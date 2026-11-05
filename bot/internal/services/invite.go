package services

import "strings"

// SelfLinkURL builds a t.me deep link for a phone, or nil when the username is
// empty. The payload is the same b_<base64 phone> that handleSelfLink expects.
func SelfLinkURL(username string) func(phone string) string {
	username = normalizeBotUsername(username)
	if username == "" {
		return nil
	}
	return func(phone string) string {
		return "https://t.me/" + username + "?start=" + SelfLinkPayload(phone)
	}
}

// AppendInvite appends a Telegram invite to an SMS body while staying inside the
// API's byte limit. The link is reserved before the body is truncated: cutting
// the body and then appending would exceed the limit and the API would reject
// the message.
func AppendInvite(body, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return body
	}
	suffix := "\n\nGet offers on Telegram: " + link
	if len(suffix) >= MaxSMSBytes {
		return TruncateToMaxBytes(body, MaxSMSBytes)
	}
	return TruncateToMaxBytes(strings.TrimSpace(body), MaxSMSBytes-len(suffix)) + suffix
}
