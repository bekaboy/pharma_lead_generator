package services

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	tb "gopkg.in/telebot.v4"
)

// Outbound Telegram direct messages.

// TelegramMessage is one prepared direct message.
type TelegramMessage struct {
	ChatID int64
	// PhotoURL is the product image. Telegram fetches it by URL, so it has to
	// be publicly reachable; a licence's private presigned link is deliberately
	// not usable here.
	PhotoURL  string
	Caption   string
	Buttons   []TelegramAction
	RequestID string
}

// TelegramAction is an inline button on a direct message.
type TelegramAction struct {
	// Data goes in callback_data, which Telegram caps at 64 bytes.
	Data  string
	Text  string
	Style string
}

// The callback prefixes for direct-message buttons.
const (
	// CallbackLead prefixes a lead action. It carries the contact's phone and
	// the action, e.g. "lead:+251911000001:quote". Exported because the single
	// telebot callback handler has to route on it.
	CallbackLead = "lead"
)

// BuildLeadCallback builds the callback data for a direct-message button.
//
// The phone is carried rather than a row id so a button works without a lookup,
// and it is the smallest stable identifier available. The payload is well inside
// Telegram's 64-byte budget, and a caller that made it longer would get a
// silent failure: an over-long callback_data is dropped by the API and the
// button arrives dead.
func BuildLeadCallback(phone, action string) string {
	return fmt.Sprintf("%s:%s:%s", CallbackLead, phone, action)
}

// ParseLeadCallback splits a lead callback back into its parts.
func ParseLeadCallback(data string) (phone, action string, ok bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || parts[0] != CallbackLead {
		return "", "", false
	}
	if strings.TrimSpace(parts[1]) == "" || strings.TrimSpace(parts[2]) == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// Lead actions.
const (
	LeadQuote         = "quote"
	LeadNotInterested = "no"
	LeadCallbackReq   = "call"
)

// LeadAction describes a button and what it records.
type LeadAction struct {
	Code string
	Text string
	// EventType is what a tap writes to the contact's timeline.
	EventType string
	Label     string
}

// LeadActions are the buttons attached to a promotional direct message.
//
// Every one writes to the contact's timeline, so a tap is a signal rather than
// a dead end: a pharmacy that taps "Request quote" becomes a lead the operator
// can act on, which is the whole reason to send on Telegram rather than SMS.
func LeadActions(phone string) []TelegramAction {
	defs := []LeadAction{
		{LeadQuote, "📋 Request quote", EventQuoteRequested, "requested a quote"},
		{LeadNotInterested, "🚫 Not interested", EventConsentWithdrawn, "opted out"},
		{LeadCallbackReq, "📞 Call me", EventCallbackRequested, "asked to be called"},
	}
	out := make([]TelegramAction, 0, len(defs))
	for _, d := range defs {
		out = append(out, TelegramAction{Data: BuildLeadCallback(phone, d.Code), Text: d.Text})
	}
	return out
}

// LeadEventType maps a button code to the timeline event it records.
//
// "Not interested" records a consent withdrawal rather than a note: a contact
// saying they are not interested is withdrawing consent, and treating it as
// merely a note would leave them opted in for the next send.
func LeadEventType(action string) (eventType, label string, ok bool) {
	switch action {
	case LeadQuote:
		return EventQuoteRequested, "requested a quote", true
	case LeadNotInterested:
		return EventConsentWithdrawn, "opted out", true
	case LeadCallbackReq:
		return EventCallbackRequested, "asked to be called", true
	default:
		return "", "", false
	}
}

// ErrDailyBudgetExhausted means the day's direct-message allowance is spent.
var ErrDailyBudgetExhausted = errors.New("telegram daily message budget exhausted")

// TelegramSender delivers direct messages.
type TelegramSender struct {
	bot   *tb.Bot
	pacer *DMPacer
	// dryRun stops the sender actually dispatching, so a direct message can be
	// previewed through the same code path it will later run.
	dryRun bool
}

// NewTelegramSender builds the sender.
func NewTelegramSender(bot *tb.Bot, dailyCap int) *TelegramSender {
	pacer := NewDMPacer(NewTelegramLimits())
	pacer.SetDailyCap(dailyCap)
	return &TelegramSender{bot: bot, pacer: pacer}
}

// Pacer exposes the pacer, for reporting and tests.
func (s *TelegramSender) Pacer() *DMPacer { return s.pacer }

// SetDryRun switches delivery between previewing and sending.
func (s *TelegramSender) SetDryRun(on bool) { s.dryRun = on }

// SendDM delivers one prepared message.
//
// The budget is reserved before the pacer waits, and refunded if the send turns
// out to be impossible, so a slow rate limit does not consume the day's
// allowance for messages that were never sent.
func (s *TelegramSender) SendDM(ctx context.Context, msg TelegramMessage) error {
	if msg.ChatID == 0 {
		return fmt.Errorf("no telegram chat id")
	}
	if s.bot == nil {
		return fmt.Errorf("telegram is not available")
	}
	if s.dryRun {
		return nil
	}

	if !s.pacer.AllowBudget(time.Now()) {
		return ErrDailyBudgetExhausted
	}
	if err := s.pacer.Wait(ctx, msg.ChatID); err != nil {
		s.pacer.Refund()
		return err
	}

	var (
		payload any
		markup  *tb.ReplyMarkup
	)

	if strings.TrimSpace(msg.PhotoURL) != "" {
		photo := &tb.Photo{File: tb.FromURL(msg.PhotoURL), Caption: truncateCaption(msg.Caption)}
		payload = photo
	} else {
		payload = truncateCaption(msg.Caption)
	}

	if len(msg.Buttons) > 0 {
		markup = &tb.ReplyMarkup{}
		var row []tb.Btn
		for _, b := range msg.Buttons {
			// A callback that exceeds Telegram's limit is dropped by the API
			// and arrives as a dead button, so it is checked here where the
			// problem can still be reported.
			if len(b.Data) > telegramCallbackLimit {
				return fmt.Errorf("button callback data is %d bytes, over Telegram's %d",
					len(b.Data), telegramCallbackLimit)
			}
			row = append(row, tb.Btn{Text: b.Text, Data: b.Data})
		}
		markup.Inline(markup.Row(row...))
	}

	var err error
	if markup != nil {
		_, err = s.bot.Send(&tb.Chat{ID: msg.ChatID}, payload, markup)
	} else {
		_, err = s.bot.Send(&tb.Chat{ID: msg.ChatID}, payload)
	}
	if err != nil {
		s.pacer.Refund()
		return fmt.Errorf("send telegram dm to %d: %w", msg.ChatID, err)
	}
	return nil
}

// telegramCallbackLimit is the API's documented callback_data ceiling.
const telegramCallbackLimit = 64

// telegramCaptionLimit is the caption length ceiling for a photo.
const telegramCaptionLimit = 1024

func truncateCaption(caption string) string {
	return truncateUTF8(caption, telegramCaptionLimit)
}

// selfLinkPrefix marks a self-link payload.
const selfLinkPrefix = "b_"

// SelfLinkPayload is the deep-link parameter a contact uses to link their own
// Telegram account to their record.
//
// The phone is base64url encoded rather than embedded literally. A "+" in a URL
// query value decodes as a space, so a raw "+251911000001" arrives as
// " 251911000001" and the lookup silently finds nothing. Base64url's alphabet
// carries neither "+" nor "/", and its padding is stripped, so the value
// survives a round trip through a link unchanged.
//
// A contact who messages the bot directly is far more willing to be messaged on
// Telegram than one who has merely agreed to SMS, so the self-link is treated
// as Telegram opt-in.
func SelfLinkPayload(phone string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(phone))
	return selfLinkPrefix + encoded
}

// ParseSelfLink extracts the phone from a /start payload.
func ParseSelfLink(payload string) (phone string, ok bool) {
	payload = strings.TrimSpace(payload)
	if len(payload) <= len(selfLinkPrefix) ||
		!strings.EqualFold(payload[:len(selfLinkPrefix)], selfLinkPrefix) {
		return "", false
	}

	decoded, err := base64.RawURLEncoding.DecodeString(payload[len(selfLinkPrefix):])
	if err != nil {
		// A literal phone number is accepted for links that were already sent
		// out before the encoding existed.
		if looksLikePhone(payload[len(selfLinkPrefix):]) {
			return payload[len(selfLinkPrefix):], true
		}
		return "", false
	}

	phone = strings.TrimSpace(string(decoded))
	if phone == "" {
		return "", false
	}
	return phone, true
}

// looksLikePhone is a permissive check for a bare number in a link payload.
func looksLikePhone(s string) bool {
	if len(s) < 5 {
		return false
	}
	digits := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+':
		default:
			return false
		}
	}
	return digits >= 5
}

// ChannelTitle resolves a channel's title through getChat. It is the boot and
// boot-time check that the bot can see the channel; a numeric id alone
// proves nothing.
func (s *TelegramSender) ChannelTitle(ctx context.Context, chatID int64) (string, error) {
	if chatID == 0 {
		return "", fmt.Errorf("no channel id")
	}
	if s.bot == nil {
		return "", fmt.Errorf("telegram is not available")
	}
	chat, err := s.bot.ChatByID(chatID)
	if err != nil {
		return "", err
	}
	if chat == nil {
		return "", fmt.Errorf("channel %d not found", chatID)
	}
	return chat.Title, nil
}

// SendChannelPost publishes one plain message to a channel and returns its id.
// It deliberately bypasses the DM pacer: a channel post is one message, and
// spending the day's direct-message budget on it would be wrong.
func (s *TelegramSender) SendChannelPost(ctx context.Context, chatID int64, body string) (int, error) {
	return s.SendChannelCard(ctx, chatID, ChannelCard{Text: body, Caption: body}, 0)
}

// SendChannelCard publishes a rich channel post. A photo is attempted first;
// if Telegram cannot fetch it (or rejects the caption), the same content is
// sent as text so a broken image URL never suppresses the post. The thread id
// targets a forum topic; zero means the chat's general topic.
func (s *TelegramSender) SendChannelCard(ctx context.Context, chatID int64, card ChannelCard, threadID int64) (int, error) {
	if chatID == 0 {
		return 0, fmt.Errorf("no channel id")
	}
	if s.bot == nil {
		return 0, fmt.Errorf("telegram is not available")
	}

	text := strings.TrimSpace(card.Text)
	caption := strings.TrimSpace(card.Caption)
	if text == "" {
		text = caption
	}
	if text == "" {
		return 0, fmt.Errorf("empty channel post")
	}
	markup := channelURLMarkup(card.Buttons)
	opts := &tb.SendOptions{ThreadID: int(threadID)}

	if photoURL := strings.TrimSpace(card.PhotoURL); photoURL != "" && caption != "" {
		photo := &tb.Photo{File: tb.FromURL(photoURL), Caption: truncateCaption(caption)}
		msg, err := s.bot.Send(tb.ChatID(chatID), photo, markup, tb.ModeMarkdown, opts)
		if err == nil {
			return msg.ID, nil
		}
		log.Printf("channel photo for %d failed, falling back to text: %v", chatID, err)
	}

	msg, err := s.bot.Send(tb.ChatID(chatID), truncateChannelText(text), markup, tb.ModeMarkdown, opts)
	if err != nil {
		return 0, err
	}
	return msg.ID, nil
}

const telegramChannelTextLimit = 4096

func truncateChannelText(text string) string {
	return truncateUTF8(text, telegramChannelTextLimit)
}

// truncateUTF8 cuts text to a byte budget without splitting a rune. Telegram's
// caption limit is enforced in bytes by the API client, and a cut mid-character
// would render as a replacement glyph.
func truncateUTF8(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	cut := []byte(text)[:limit]
	for len(cut) > 0 && !utf8.Valid(cut) {
		cut = cut[:len(cut)-1]
	}
	return strings.TrimSpace(string(cut)) + "…"
}

// channelURLMarkup builds link buttons for a channel card. Callback buttons are
// deliberately not used: channel viewers are not in a private bot chat, and a
// callback press has no conversation to update.
func channelURLMarkup(buttons []ChannelURLButton) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	added := false
	for _, b := range buttons {
		text := strings.TrimSpace(b.Text)
		link := strings.TrimSpace(b.URL)
		if text == "" || link == "" {
			continue
		}
		u, err := url.Parse(link)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "tg") {
			continue
		}
		markup.Inline(markup.Row(tb.Btn{Text: text, URL: link}))
		added = true
	}
	if !added {
		return nil
	}
	return markup
}
