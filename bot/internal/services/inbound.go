package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Inbound handling: replies arriving from contacts.
//
// The bot could previously only send. A reply generated no record, and a
// contact who wanted to stop generated none either -- there was no path by
// which consent could be withdrawn.

// Keyword is a matched reply intent.
type Keyword struct {
	Code    string
	Action  string
	Label   string
	Aliases []string
}

// keywords are matched against a trimmed, lowercased reply.
//
// The order is significant: the first keyword that matches wins, so the
// specific intents are listed before the generic one. Matching "how much is it
// and I am interested" as a price question is more useful than filing it under
// the generic interest intent.
var keywords = []Keyword{
	{Code: "stop", Action: "consent_withdrawn", Label: "opted out",
		Aliases: []string{"stop", "stopall", "stopallmessages", "stop sending",
			"unsubscribe", "unsubscribed", "optout", "opt out", "cancel", "end",
			"quit", "remove", "remove me", "do not contact", "no thanks"}},
	{Code: "price", Action: "interest", Label: "asked for price",
		Aliases: []string{"price", "prices", "pricing", "how much", "cost"}},
	{Code: "quote", Action: "quote_requested", Label: "requested a quote",
		Aliases: []string{"quote", "quotation", "order", "supply", "deliver", "invoice"}},
	{Code: "callback", Action: "callback_requested", Label: "asked to be called",
		Aliases: []string{"call", "call back", "call me", "callback", "ring me", "phone me"}},
	{Code: "interested", Action: "interest", Label: "expressed interest",
		// Deliberately excluding bare "ok", "sure", "y" and "more". A one-word
		// reply that short to a promotional SMS is not a reliable interest
		// signal, and treating it as one fills the pipeline with noise the
		// operator has to triage.
		Aliases: []string{"interested", "yes", "yes please", "send info", "more info", "details"}},
}

// MatchKeyword finds the intent of a reply.
//
// Matching is by whole word, or by whole phrase for a multi-word alias. It is
// deliberately not substring matching: a naive contains() check for "cancel"
// would treat "cancelled cheque" as an opt-out, and one for "ok" would match
// every message containing "stock". Either error silently changes what happens
// to a contact's consent, so the boundaries are enforced.
func MatchKeyword(text string) (Keyword, bool) {
	words := strings.Fields(normaliseReply(text))
	if len(words) == 0 {
		return Keyword{}, false
	}

	for _, k := range keywords {
		for _, alias := range k.Aliases {
			if containsPhrase(words, strings.Fields(alias)) {
				return k, true
			}
		}
	}
	return Keyword{}, false
}

// containsPhrase reports whether words contain the phrase, on word boundaries.
//
// A one-word phrase only matches a whole word, so "stop" matches "stop" and
// "stop." but never "stopwatch" or "cancelled".
func containsPhrase(words, phrase []string) bool {
	if len(phrase) == 0 || len(phrase) > len(words) {
		return false
	}
	for i := 0; i+len(phrase) <= len(words); i++ {
		match := true
		for j := range phrase {
			if words[i+j] != phrase[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// normaliseReply lowercases and normalises punctuation for matching.
//
// Punctuation between words becomes a space, so "stop." does not become
// "stopx". A hyphen between letters is removed rather than spaced, so
// "un-subscribe" and "call-back" collapse onto their ordinary spellings
// instead of splitting into words that match nothing.
func normaliseReply(text string) string {
	var b strings.Builder
	runes := []rune(strings.ToLower(strings.TrimSpace(text)))

	for i, r := range runes {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			// Drop when it joins two word characters; otherwise it is
			// punctuation and separates.
			joins := i > 0 && isWordRune(runes[i-1]) && i+1 < len(runes) && isWordRune(runes[i+1])
			if !joins {
				b.WriteRune(' ')
			}
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

// CustomerEvent is one entry on a contact's timeline.
type CustomerEvent struct {
	ID                int64
	CompanyID         string
	BuyerID           *string
	Phone             string
	EventType         string
	Body              string
	CampaignID        *string
	ProviderMessageID string
	Metadata          map[string]any
	CreatedAt         time.Time
}

// Event types recorded on the customer timeline.
const (
	EventMessageSent       = "message_sent"
	EventMessageDelivered  = "message_delivered"
	EventMessageFailed     = "message_failed"
	EventReplyReceived     = "reply_received"
	EventConsentWithdrawn  = "consent_withdrawn"
	EventInterest          = "interest"
	EventQuoteRequested    = "quote_requested"
	EventCallbackRequested = "callback_requested"
	EventNote              = "note"
)

// RecordCustomerEvent appends to a contact's timeline.
func (c *SupabaseClient) RecordCustomerEvent(ctx context.Context, e CustomerEvent) (int64, error) {
	metadata := e.Metadata
	if metadata == nil {
		metadata = map[string]any{}
	}
	// pgx cannot encode map[string]any into jsonb directly; the same mistake
	// made every detailed audit row disappear. Encode explicitly.
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return 0, fmt.Errorf("encode customer event metadata: %w", err)
	}

	var id int64
	err = c.pool.QueryRow(ctx, `
		INSERT INTO customer_events
		  (company_id, buyer_id, phone, event_type, body, campaign_id, provider_message_id, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id
	`, e.CompanyID, e.BuyerID, e.Phone, e.EventType, e.Body,
		e.CampaignID, e.ProviderMessageID, string(encoded)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("record customer event: %w", err)
	}
	return id, nil
}

// CustomerEvents returns a contact's timeline, newest first.
func (c *SupabaseClient) CustomerEvents(ctx context.Context, companyID, phone string, limit int) ([]CustomerEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 25
	}

	rows, err := c.pool.Query(ctx, `
		SELECT id, company_id, buyer_id, phone, event_type, body, campaign_id,
		       provider_message_id, metadata, created_at
		  FROM customer_events
		 WHERE company_id = $1 AND phone = $2
		 ORDER BY created_at DESC
		 LIMIT $3
	`, companyID, phone, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []CustomerEvent{}
	for rows.Next() {
		var e CustomerEvent
		if err := rows.Scan(&e.ID, &e.CompanyID, &e.BuyerID, &e.Phone, &e.EventType,
			&e.Body, &e.CampaignID, &e.ProviderMessageID, &e.Metadata, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// InboundMessage is a reply received through the httpSMS webhook.
type InboundMessage struct {
	ID         int64
	MessageID  string
	CompanyID  string
	BuyerID    *string
	Contact    string
	Content    string
	ReceivedAt time.Time
	Matched    string
	Handled    bool
}

// FindBuyerByPhone resolves a contact to a buyer within an organisation.
func (c *SupabaseClient) FindBuyerByPhone(ctx context.Context, companyID, phone string) (*Buyer, error) {
	var b Buyer
	err := c.pool.QueryRow(ctx, `
		SELECT id, company_id, phone_number, name, region, tags, opt_in
		  FROM buyers
		 WHERE company_id = $1 AND phone_number = $2
	`, companyID, phone).Scan(&b.ID, &b.CompanyID, &b.Phone, &b.Name,
		&b.Region, &b.Tags, &b.OptIn)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// SetBuyerOptIn records or withdraws a contact's marketing consent.
//
// Consent is per contact, and it can be withdrawn after the fact even when it
// was agreed up front, so this has to work in both directions.
func (c *SupabaseClient) SetBuyerOptIn(ctx context.Context, companyID, phone string, optIn bool) error {
	tag, err := c.pool.Exec(ctx,
		`UPDATE buyers SET opt_in = $3 WHERE company_id = $1 AND phone_number = $2`,
		companyID, phone, optIn)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetBuyerTelegramOptIn records the Telegram half of a contact's consent.
//
// It is separate from SetBuyerOptIn because the two channels are independent:
// a contact may stop Telegram messages and still want SMS, or the reverse.
func (c *SupabaseClient) SetBuyerTelegramOptIn(ctx context.Context, companyID, phone string, optIn bool) error {
	tag, err := c.pool.Exec(ctx,
		`UPDATE buyers SET telegram_opt_in = $3 WHERE company_id = $1 AND phone_number = $2`,
		companyID, phone, optIn)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// FindBuyerByChatID resolves the contact behind a Telegram chat. It returns nil
// (not an error) when the chat is not linked to a contact.
func (c *SupabaseClient) FindBuyerByChatID(ctx context.Context, chatID int64) (*Buyer, error) {
	if chatID == 0 {
		return nil, nil
	}
	var b Buyer
	err := c.pool.QueryRow(ctx, `
		SELECT `+buyerColumns+`
		  FROM buyers
		 WHERE telegram_chat_id = $1
		 LIMIT 1
	`, chatID).Scan(buyerScanDest(&b)...)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// ClaimInboundMessage records a reply, reporting whether it is new.
//
// The httpSMS message id is the natural idempotency key: a redelivered webhook
// must not re-process a reply, or a STOP would be counted twice and the
// notification would go out twice.
func (c *SupabaseClient) ClaimInboundMessage(ctx context.Context, in InboundMessage) (bool, error) {
	tag, err := c.pool.Exec(ctx, `
		INSERT INTO inbound_messages (message_id, company_id, buyer_id, contact, content, matched, handled)
		VALUES ($1, $2, $3, $4, $5, $6, false)
		ON CONFLICT (message_id) DO NOTHING
	`, in.MessageID, in.CompanyID, in.BuyerID, in.Contact, in.Content, in.Matched)
	if err != nil {
		return false, fmt.Errorf("claim inbound message: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// MarkInboundHandled flags a reply as processed.
func (c *SupabaseClient) MarkInboundHandled(ctx context.Context, messageID string) error {
	_, err := c.pool.Exec(ctx,
		`UPDATE inbound_messages SET handled = true WHERE message_id = $1`, messageID)
	return err
}

// TouchBuyerContacted records that a contact has just been messaged, which is
// what the frequency cap counts against.
func (c *SupabaseClient) TouchBuyerContacted(ctx context.Context, buyerID string, at time.Time) error {
	_, err := c.pool.Exec(ctx,
		`UPDATE buyers SET last_contacted_at = $2 WHERE id = $1`, buyerID, at)
	return err
}

// FindCompanyForContactAnyWorkspace resolves a contact's organisation across
// all workspaces. This is used when a contact self-links via SMS: they are not
// an admin, so we don't have a workspace context, but the phone number itself
// uniquely identifies the buyer record.
func (c *SupabaseClient) FindCompanyForContactAnyWorkspace(ctx context.Context, contact string) (*Company, error) {
	contact = strings.TrimSpace(contact)
	if contact == "" {
		return nil, nil
	}

	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT co.id, co.name, COALESCE(co.telegram_chat_id, 0), co.api_key, co.invite_code, co.created_at
		  FROM buyers b
		  JOIN companies co ON co.id = b.company_id AND co.deleted_at IS NULL
		 WHERE b.phone_number = $1
		 ORDER BY b.created_at DESC
		 LIMIT 1
	`, contact).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// FindCompanyForContact resolves the organisation a reply belongs to.
//
// The buyers table is the join between a contact and the organisation marketing
// to them. Where a number appears under several organisations, the most
// recently added record wins: that is the one the operator is working with.
// The workspace predicate keeps an identical phone number on the other admin's
// list out of the result entirely.
func (c *SupabaseClient) FindCompanyForContact(ctx context.Context, workspaceID, contact string) (*Company, error) {
	contact = strings.TrimSpace(contact)
	if contact == "" || strings.TrimSpace(workspaceID) == "" {
		return nil, nil
	}

	var comp Company
	err := c.pool.QueryRow(ctx, `
		SELECT co.id, co.name, COALESCE(co.telegram_chat_id, 0), co.api_key, co.invite_code, co.created_at
		  FROM buyers b
		  JOIN companies co ON co.id = b.company_id AND co.deleted_at IS NULL
		 WHERE b.phone_number = $1 AND co.workspace_id = $2
		 ORDER BY b.created_at DESC
		 LIMIT 1
	`, contact, workspaceID).Scan(&comp.ID, &comp.Name, &comp.TelegramChatID, &comp.APIKey,
		&comp.InviteCode, &comp.CreatedAt)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &comp, nil
}

// LinkBuyerTelegram records a contact's Telegram chat against their record.
//
// The chat id comes from Telegram rather than from the link payload, so a
// contact can only ever link their own account: a link shared with someone else
// records their chat, not the sender's.
//
// Linking also records Telegram consent. A contact who went to the trouble of
// messaging the bot directly is far more willing to hear from it than one who
// has only agreed to SMS, and the two consents are kept separate so neither
// implies the other.
func (c *SupabaseClient) LinkBuyerTelegram(ctx context.Context, companyID, phone string, chatID int64, firstName, username string) error {
	name := strings.TrimSpace(firstName)
	if name == "" {
		name = strings.TrimSpace(username)
	}

	tag, err := c.pool.Exec(ctx, `
		UPDATE buyers
		   SET telegram_chat_id = $3, telegram_opt_in = true,
		       telegram_username = $5,
		       name = CASE WHEN btrim(name) = '' AND $4 <> '' THEN $4 ELSE name END
		 WHERE company_id = $1 AND phone_number = $2
	`, companyID, phone, chatID, name, username)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
