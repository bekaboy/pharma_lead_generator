package services

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// Channel/group registry and channel-post ledger.
//
// A "channel" here is any Telegram chat the bot may publish to: a broadcast
// channel, a group or a supergroup. The numeric chat id is the identity, because
// a @username can be changed by its owner. The bot registers a chat when an
// admin adds it, and a multi-target post records one batch id shared by every
// copy that was published.

const (
	ChannelChatChannel    = "channel"
	ChannelChatGroup      = "group"
	ChannelChatSuperGroup = "supergroup"
)

// NormaliseChannelChatType validates a Telegram chat type for posting.
func NormaliseChannelChatType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ChannelChatChannel:
		return ChannelChatChannel, nil
	case ChannelChatGroup:
		return ChannelChatGroup, nil
	case ChannelChatSuperGroup, "super group":
		return ChannelChatSuperGroup, nil
	default:
		return "", fmt.Errorf("unsupported channel chat type %q", raw)
	}
}

// SupportedChannelChatType reports whether a chat type can be a post target.
func SupportedChannelChatType(raw string) bool {
	_, err := NormaliseChannelChatType(raw)
	return err == nil
}

// ChannelChatTypeLabel is the operator-facing name for a target kind.
func ChannelChatTypeLabel(raw string) string {
	switch raw {
	case ChannelChatChannel:
		return "Channel"
	case ChannelChatGroup:
		return "Group"
	case ChannelChatSuperGroup:
		return "Supergroup"
	default:
		return "Chat"
	}
}

// ChannelTarget is the destination of a channel post.
//
// ID is empty when the target is configured only through TELEGRAM_CHANNEL_ID
// and has not been seen before; SaveChannelPostRecord creates the row then.
type ChannelTarget struct {
	ID              string
	CompanyID       string
	ChatID          int64
	Title           string
	ChatType        string
	Username        string
	AddedBy         int64
	Active          bool
	MessageThreadID int64
}

// ChannelURLButton is a link button attached to a channel card. Channel posts
// use URL buttons rather than callback buttons: viewers are not necessarily
// interacting with the bot's private chat.
type ChannelURLButton struct {
	Text string
	URL  string
}

// ChannelCard is one rich channel post. Caption is used with the photo and Text
// is the fallback when Telegram cannot fetch the image.
type ChannelCard struct {
	PhotoURL string
	Caption  string
	Text     string
	Buttons  []ChannelURLButton
}

// ChannelPost is one ledger row, joined with its destination.
type ChannelPost struct {
	ID                string
	ChannelID         string
	CompanyID         string
	ChannelTitle      string
	ChatType          string
	MedicineIDs       []string
	Body              string
	TelegramMessageID int
	PostedAt          time.Time
	PostedBy          int64
	BatchID           string
	MessageThreadID   int64
}

// ChannelSender is the subset of TelegramSender used by the poster. It is an
// interface so the multi-target path can be tested without a live bot.
type ChannelSender interface {
	SendChannelPost(ctx context.Context, chatID int64, body string) (int, error)
	SendChannelCard(ctx context.Context, chatID int64, card ChannelCard, threadID int64) (int, error)
	ChannelTitle(ctx context.Context, chatID int64) (string, error)
}

func scanChannelTarget(row rowScanner, t *ChannelTarget) error {
	var chatType string
	if err := row.Scan(&t.ID, &t.CompanyID, &t.ChatID, &t.Title, &chatType,
		&t.Username, &t.AddedBy, &t.Active, &t.MessageThreadID); err != nil {
		return err
	}
	if normalised, err := NormaliseChannelChatType(chatType); err == nil {
		t.ChatType = normalised
	} else {
		t.ChatType = ChannelChatChannel
	}
	return nil
}

const channelTargetColumns = `id::text, company_id::text, chat_id, COALESCE(title,''),
	COALESCE(chat_type,'channel'), COALESCE(username,''), COALESCE(added_by,0),
	COALESCE(active,true), COALESCE(message_thread_id,0)`

// ResolveChannel finds one destination to post to. A configured numeric id wins
// over a stored target, so an operator can move the destination by changing the
// environment without editing rows. The configured id is the legacy fallback.
func (c *SupabaseClient) ResolveChannel(ctx context.Context, companyID string, configuredChatID int64) (*ChannelTarget, error) {
	if configuredChatID != 0 {
		var t ChannelTarget
		err := scanChannelTarget(c.pool.QueryRow(ctx, `
			SELECT `+channelTargetColumns+`
			  FROM telegram_channels
			 WHERE chat_id = $1
		`, configuredChatID), &t)
		if err == nil {
			return &t, nil
		}
		if !errors.Is(err, errNoRowsSentinel) {
			return nil, err
		}
		return &ChannelTarget{
			CompanyID: companyID, ChatID: configuredChatID,
			ChatType: ChannelChatChannel, Active: true,
		}, nil
	}

	var t ChannelTarget
	err := scanChannelTarget(c.pool.QueryRow(ctx, `
		SELECT `+channelTargetColumns+`
		  FROM telegram_channels
		 WHERE company_id = $1 AND active = true
		   AND COALESCE(chat_type,'channel') IN ('channel','group','supergroup')
		 ORDER BY created_at ASC
		 LIMIT 1
	`, companyID), &t)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListChannelTargets returns every registered target for an organisation,
// including paused ones, so the manager can show and toggle them.
func (c *SupabaseClient) ListChannelTargets(ctx context.Context, companyID string) ([]ChannelTarget, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT `+channelTargetColumns+`
		  FROM telegram_channels
		 WHERE company_id = $1
		   AND COALESCE(chat_type,'channel') IN ('channel','group','supergroup')
		 ORDER BY active DESC, updated_at DESC, created_at DESC
		 LIMIT 100
	`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ChannelTarget
	for rows.Next() {
		var t ChannelTarget
		if err := scanChannelTarget(rows, &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ChannelTargetsForCompany returns active targets, falling back to the
// configured legacy id when the registry has nothing usable.
func (c *SupabaseClient) ChannelTargetsForCompany(ctx context.Context, companyID string, configuredChatID int64) ([]ChannelTarget, error) {
	all, err := c.ListChannelTargets(ctx, companyID)
	if err != nil {
		return nil, err
	}
	active := make([]ChannelTarget, 0, len(all))
	for _, t := range all {
		if t.Active {
			active = append(active, t)
		}
	}
	if len(active) > 0 {
		return active, nil
	}
	// The configured id is a legacy fallback for a chat that has never been
	// registered. If that chat is already a paused row, the pause wins: the
	// environment variable must not silently resurrect it.
	if configuredChatID != 0 {
		for _, t := range all {
			if t.ChatID == configuredChatID {
				return active, nil
			}
		}
		return []ChannelTarget{{
			CompanyID: companyID, ChatID: configuredChatID,
			ChatType: ChannelChatChannel, Active: true,
		}}, nil
	}
	if len(all) > 0 {
		return active, nil
	}
	return nil, ErrNotFound
}

// ChannelRegistry returns every registered target plus a synthetic entry for a
// configured legacy id that is not in the table yet. Synthetic entries have an
// empty ID and cannot be paused from the manager.
func (c *SupabaseClient) ChannelRegistry(ctx context.Context, companyID string, configuredChatID int64) ([]ChannelTarget, error) {
	all, err := c.ListChannelTargets(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if configuredChatID != 0 {
		found := false
		for _, t := range all {
			if t.ChatID == configuredChatID {
				found = true
				break
			}
		}
		if !found {
			all = append([]ChannelTarget{{
				CompanyID: companyID, ChatID: configuredChatID,
				ChatType: ChannelChatChannel, Active: true,
			}}, all...)
		}
	}
	return all, nil
}

// RegisterChannel records a chat the bot was added to by an admin. Re-adding a
// chat reactivates it and refreshes its title/type/username.
func (c *SupabaseClient) RegisterChannel(ctx context.Context, companyID string, chatID int64,
	title, chatType, username string, addedBy int64) (*ChannelTarget, error) {
	kind, err := NormaliseChannelChatType(chatType)
	if err != nil {
		return nil, err
	}
	if chatID == 0 {
		return nil, fmt.Errorf("no chat id")
	}
	title = strings.TrimSpace(title)
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")

	var t ChannelTarget
	err = scanChannelTarget(c.pool.QueryRow(ctx, `
		INSERT INTO telegram_channels
		       (company_id, chat_id, title, active, chat_type, username, added_by, updated_at)
		VALUES ($1, $2, $3, true, $4, $5, $6, now())
		ON CONFLICT (chat_id) DO UPDATE
		   SET company_id = EXCLUDED.company_id,
		       title = CASE WHEN EXCLUDED.title <> '' THEN EXCLUDED.title
		                    ELSE telegram_channels.title END,
		       active = true,
		       chat_type = EXCLUDED.chat_type,
		       username = CASE WHEN EXCLUDED.username <> '' THEN EXCLUDED.username
		                       ELSE telegram_channels.username END,
		       added_by = CASE WHEN EXCLUDED.added_by <> 0 THEN EXCLUDED.added_by
		                       ELSE telegram_channels.added_by END,
		       updated_at = now()
		RETURNING `+channelTargetColumns,
		companyID, chatID, title, kind, username, addedBy), &t)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// SetChannelActive pauses or resumes a registered target.
func (c *SupabaseClient) SetChannelActive(ctx context.Context, companyID string, chatID int64, active bool) error {
	tag, err := c.pool.Exec(ctx, `
		UPDATE telegram_channels
		   SET active = $3, updated_at = now()
		 WHERE company_id = $1 AND chat_id = $2
	`, companyID, chatID, active)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetChannelThread stores the default forum topic for a target. Zero means the
// chat's general topic.
func (c *SupabaseClient) SetChannelThread(ctx context.Context, companyID string, chatID, threadID int64) error {
	tag, err := c.pool.Exec(ctx, `
		UPDATE telegram_channels
		   SET message_thread_id = $3, updated_at = now()
		 WHERE company_id = $1 AND chat_id = $2
	`, companyID, chatID, threadID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// NewChannelBatchID creates the id shared by all copies of a multi-target post.
func NewChannelBatchID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// SaveChannelPost records a post after Telegram accepted it. It is the
// single-target compatibility entry point used by older tests and callers.
func (c *SupabaseClient) SaveChannelPost(ctx context.Context, companyID string, chatID int64, title string,
	medicineIDs []string, body string, telegramMessageID int, postedBy int64) (string, error) {
	return c.SaveChannelPostRecord(ctx, ChannelTarget{
		CompanyID: companyID, ChatID: chatID, Title: title,
		ChatType: ChannelChatChannel, Active: true,
	}, medicineIDs, body, "", 0, telegramMessageID, postedBy)
}

// SaveChannelPostRecord records a post and creates/refreshes the target row.
// The two writes share a transaction so a post that exists in Telegram always
// has a ledger row here.
func (c *SupabaseClient) SaveChannelPostRecord(ctx context.Context, target ChannelTarget,
	medicineIDs []string, body, batchID string, threadID int64, telegramMessageID int, postedBy int64) (string, error) {
	if medicineIDs == nil {
		// The column is NOT NULL; a text-only post still records an empty set.
		medicineIDs = []string{}
	}
	kind, err := NormaliseChannelChatType(target.ChatType)
	if err != nil {
		kind = ChannelChatChannel
	}
	username := strings.TrimPrefix(strings.TrimSpace(target.Username), "@")
	title := strings.TrimSpace(target.Title)
	if threadID == 0 {
		threadID = target.MessageThreadID
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	var channelID string
	err = tx.QueryRow(ctx, `
		INSERT INTO telegram_channels
		       (company_id, chat_id, title, active, chat_type, username, updated_at)
		VALUES ($1, $2, $3, true, $4, $5, now())
		ON CONFLICT (chat_id) DO UPDATE
		   SET company_id = EXCLUDED.company_id,
		       title = CASE WHEN EXCLUDED.title <> '' THEN EXCLUDED.title
		                    ELSE telegram_channels.title END,
		       chat_type = EXCLUDED.chat_type,
		       username = CASE WHEN EXCLUDED.username <> '' THEN EXCLUDED.username
		                       ELSE telegram_channels.username END,
		       updated_at = now()
		RETURNING id::text
	`, target.CompanyID, target.ChatID, title, kind, username).Scan(&channelID)
	if err != nil {
		return "", err
	}

	var postID string
	err = tx.QueryRow(ctx, `
		INSERT INTO channel_posts
		       (channel_id, company_id, medicine_ids, body, telegram_message_id,
		        batch_id, message_thread_id, posted_at, posted_by)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6,'')::uuid, $7, now(), $8)
		RETURNING id::text
	`, channelID, target.CompanyID, medicineIDs, body, telegramMessageID,
		batchID, threadID, postedBy).Scan(&postID)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return postID, nil
}

// ListChannelPosts returns recent posts for one organisation, newest first.
func (c *SupabaseClient) ListChannelPosts(ctx context.Context, companyID string, limit, offset int) ([]ChannelPost, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := c.pool.Query(ctx, `
		SELECT p.id::text, p.channel_id::text, p.company_id::text,
		       COALESCE(ch.title,''), COALESCE(ch.chat_type,'channel'),
		       p.medicine_ids, p.body, p.telegram_message_id,
		       COALESCE(p.posted_at, p.created_at), COALESCE(p.posted_by,0),
		       COALESCE(p.batch_id::text,''), COALESCE(p.message_thread_id,0)
		  FROM channel_posts p
		  JOIN telegram_channels ch ON ch.id = p.channel_id
		 WHERE p.company_id = $1
		 ORDER BY COALESCE(p.posted_at, p.created_at) DESC, p.created_at DESC
		 LIMIT $2 OFFSET $3
	`, companyID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ChannelPost
	for rows.Next() {
		var p ChannelPost
		if err := rows.Scan(&p.ID, &p.ChannelID, &p.CompanyID, &p.ChannelTitle, &p.ChatType,
			&p.MedicineIDs, &p.Body, &p.TelegramMessageID, &p.PostedAt, &p.PostedBy,
			&p.BatchID, &p.MessageThreadID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ChannelLedger records a post after Telegram accepted it. It is an interface
// so the multi-target path can be tested without a database.
type ChannelLedger interface {
	SaveChannelPostRecord(ctx context.Context, target ChannelTarget, medicineIDs []string,
		body, batchID string, threadID int64, telegramMessageID int, postedBy int64) (string, error)
}

// ChannelPoster publishes an approved-product post to one or more targets.
type ChannelPoster struct {
	supabase ChannelLedger
	telegram ChannelSender
}

func NewChannelPoster(supabase ChannelLedger, telegram ChannelSender) *ChannelPoster {
	return &ChannelPoster{supabase: supabase, telegram: telegram}
}

// Validate calls getChat so an unreachable target is caught before the operator
// builds anything. It returns the chat title for the preview.
func (p *ChannelPoster) Validate(ctx context.Context, chatID int64) (string, error) {
	if p.telegram == nil {
		return "", fmt.Errorf("telegram is not available")
	}
	return p.telegram.ChannelTitle(ctx, chatID)
}

// Post sends a plain body and records the result. It is kept for compatibility
// with the pre-rich-card flow.
func (p *ChannelPoster) Post(ctx context.Context, target ChannelTarget, medicineIDs []string,
	body string, postedBy int64) (int, string, error) {
	return p.PostCard(ctx, target, medicineIDs, ChannelCard{Text: body, Caption: body}, "", postedBy)
}

// PostCard sends one rich card to one target and records the result. A send
// failure changes nothing; a database failure after a successful send is
// reported with the message id so the operator knows the post is live.
func (p *ChannelPoster) PostCard(ctx context.Context, target ChannelTarget, medicineIDs []string,
	card ChannelCard, batchID string, postedBy int64) (int, string, error) {
	if p.telegram == nil {
		return 0, "", fmt.Errorf("telegram is not available")
	}
	if card.Text == "" {
		card.Text = card.Caption
	}
	messageID, err := p.telegram.SendChannelCard(ctx, target.ChatID, card, target.MessageThreadID)
	if err != nil {
		return 0, "", err
	}
	log.Printf("channel post: %d product(s) to %s %d (message %d, batch %s)",
		len(medicineIDs), ChannelChatTypeLabel(target.ChatType), target.ChatID, messageID, batchID)
	postID, err := p.supabase.SaveChannelPostRecord(ctx, target, medicineIDs, card.Text,
		batchID, target.MessageThreadID, messageID, postedBy)
	if err != nil {
		return messageID, "", err
	}
	return messageID, postID, nil
}

// ===================== Channel Rendering Functions =====================
// These are extracted from the handler to be usable by the scheduler.

// renderChannelBody renders a default channel body from offers.
func renderChannelBody(offers []Offer) string {
	if len(offers) == 0 {
		return ""
	}
	company := offers[0].CompanyName
	var b strings.Builder
	fmt.Fprintf(&b, "🏷 *Pharmacy offers* — %s\n\n", escapeMD(company))
	for _, o := range offers {
		fmt.Fprintf(&b, "• *%s*", escapeMD(o.Name))
		if o.Price > 0 {
			fmt.Fprintf(&b, " — %.2f ETB", o.Price)
		}
		if o.BulkPrice > 0 {
			fmt.Fprintf(&b, " (bulk %.2f)", o.BulkPrice)
		}
		if o.UnitsPerBox > 0 {
			fmt.Fprintf(&b, " · %d/box", o.UnitsPerBox)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nOrder through your supplier.")
	return b.String()
}

// renderChannelBodyWithTemplate renders the channel body using a template config.
// This is a standalone version adapted from the handler.
func renderChannelBodyWithTemplate(offers []Offer, config ChannelTemplateConfig, grouping *ChannelGroupingConfig, inventory *ChannelInventoryFilter) string {
	if len(offers) == 0 {
		return ""
	}
	var b strings.Builder

	// Header
	if strings.TrimSpace(config.Header) != "" {
		company := ""
		if len(offers) > 0 {
			company = offers[0].CompanyName
		}
		header := strings.ReplaceAll(config.Header, "{{CompanyName}}", escapeMD(company))
		header = strings.ReplaceAll(header, "{{Category}}", "Products")
		b.WriteString(header + "\n\n")
	}

	// Handle grouping
	if grouping != nil && grouping.ByField != "" {
		groups := groupOffers(offers, grouping.ByField, grouping.SortBy, grouping.MaxPerGroup)
		for _, grp := range groups {
			if grouping.ShowHeaders && strings.TrimSpace(grouping.HeaderFmt) != "" {
				groupLabel := strings.ReplaceAll(grouping.HeaderFmt, "{{"+grouping.ByField+"}}", grp.GroupKey)
				b.WriteString(fmt.Sprintf("\n📂 *%s*\n", escapeMD(groupLabel)))
			}
			for _, o := range grp.Offers {
				b.WriteString(renderOfferLine(o, config, inventory))
			}
		}
	} else {
		for _, o := range offers {
			b.WriteString(renderOfferLine(o, config, nil))
		}
	}

	// Footer
	if strings.TrimSpace(config.Footer) != "" && len(offers) > 0 {
		o := offers[0]
		footer := config.Footer
		footer = strings.ReplaceAll(footer, "{{UnitsPerBox}}", fmt.Sprintf("%d", o.UnitsPerBox))
		footer = strings.ReplaceAll(footer, "{{BoxesPerCarton}}", fmt.Sprintf("%d", o.BoxesPerCarton))
		footer = strings.ReplaceAll(footer, "{{CompanyPhone}}", "")
		b.WriteString("\n" + footer + "\n")
	}

	b.WriteString("\nOrder through your supplier.")
	return b.String()
}

// renderOfferLine renders a single offer line using the template's item format.
func renderOfferLine(o Offer, config ChannelTemplateConfig, inventory *ChannelInventoryFilter) string {
	item := config.Item

	// Basic replacements
	item = strings.ReplaceAll(item, "{{Name}}", escapeMD(o.Name))
	item = strings.ReplaceAll(item, "{{GenericName}}", escapeMD(o.GenericName))
	item = strings.ReplaceAll(item, "{{Strength}}", escapeMD(o.Strength))
	item = strings.ReplaceAll(item, "{{DosageForm}}", escapeMD("")) // Not in Offer
	item = strings.ReplaceAll(item, "{{Brand}}", escapeMD(o.Brand))
	item = strings.ReplaceAll(item, "{{Price}}", fmt.Sprintf("%.2f", o.Price))
	item = strings.ReplaceAll(item, "{{BulkPrice}}", fmt.Sprintf("%.2f", o.BulkPrice))
	item = strings.ReplaceAll(item, "{{UnitsPerBox}}", fmt.Sprintf("%d", o.UnitsPerBox))
	item = strings.ReplaceAll(item, "{{BoxesPerCarton}}", fmt.Sprintf("%d", o.BoxesPerCarton))

	// Conditional fields
	if config.ShowRxBadge {
		item = strings.ReplaceAll(item, "{{#if RxBadge}} 🔴 Rx{{/if}}", " 🔴 Rx")
	} else {
		item = strings.ReplaceAll(item, "{{#if RxBadge}} 🔴 Rx{{/if}}", "")
	}

	if config.ShowBulkPrice && o.BulkPrice > 0 {
		item = strings.ReplaceAll(item, "{{#if BulkPrice}} (Bulk {{BulkPrice}} ETB){{/if}}", fmt.Sprintf(" (Bulk %.2f ETB)", o.BulkPrice))
	} else {
		item = strings.ReplaceAll(item, "{{#if BulkPrice}} (Bulk {{BulkPrice}} ETB){{/if}}", "")
	}

	return "• " + item + "\n"
}

// groupOffers groups offers by a field.
func groupOffers(offers []Offer, byField, sortBy string, maxPerGroup int) []OfferGroup {
	groups := make(map[string]*OfferGroup)

	for _, o := range offers {
		key := ""
		switch byField {
		case "category":
			key = o.ProductType
		case "manufacturer":
			key = "" // Not in Offer
		case "dosage_form":
			key = "" // Not in Offer
		case "rx_required":
			key = "" // Not in Offer
		case "product_type":
			key = o.ProductType
		default:
			key = o.ProductType
		}
		if key == "" {
			key = "Uncategorized"
		}

		grp, ok := groups[key]
		if !ok {
			grp = &OfferGroup{GroupKey: key, GroupLabel: key}
			groups[key] = grp
		}

		if maxPerGroup > 0 && len(grp.Offers) >= maxPerGroup {
			continue
		}
		grp.Offers = append(grp.Offers, o)
	}

	// Convert to slice
	result := make([]OfferGroup, 0, len(groups))
	for _, grp := range groups {
		// Sort within group
		sort.Slice(grp.Offers, func(i, j int) bool {
			return grp.Offers[i].Name < grp.Offers[j].Name
		})
		result = append(result, *grp)
	}

	// Sort groups by label
	sort.Slice(result, func(i, j int) bool {
		return result[i].GroupLabel < result[j].GroupLabel
	})

	return result
}

// renderChannelContact renders contact info from a company profile.
func renderChannelContact(profile *CompanyProfile) string {
	if profile == nil {
		return ""
	}
	var parts []string
	if v := strings.TrimSpace(profile.Location); v != "" {
		parts = append(parts, "📍 "+escapeMD(v))
	}
	if v := strings.TrimSpace(profile.Phone); v != "" {
		parts = append(parts, "📞 "+escapeMD(v))
	}
	if v := strings.TrimSpace(profile.Website); v != "" {
		parts = append(parts, "🌐 "+escapeMD(v))
	}
	return strings.Join(parts, "\n")
}

// escapeMD escapes Markdown special characters for Telegram.
// Moved here from handlers to be available to services.
func escapeMD(s string) string {
	r := strings.NewReplacer("_", "\\_", "*", "\\*", "`", "\\`", "[", "\\[")
	return r.Replace(s)
}
