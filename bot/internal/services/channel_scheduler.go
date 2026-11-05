package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// ChannelScheduler runs scheduled channel posts.
// It uses robfig/cron for reliable scheduling with timezone support.
type ChannelScheduler struct {
	supabase *SupabaseClient
	poster   *ChannelPoster
	cron     *cron.Cron
	entries  map[int]cron.EntryID // scheduled_post.id -> cron.EntryID
}

func NewChannelScheduler(supabase *SupabaseClient, poster *ChannelPoster) *ChannelScheduler {
	c := cron.New(cron.WithLocation(time.UTC))
	return &ChannelScheduler{
		supabase: supabase,
		poster:   poster,
		cron:     c,
		entries:  make(map[int]cron.EntryID),
	}
}

// Start loads active scheduled posts and starts the cron scheduler.
func (s *ChannelScheduler) Start(ctx context.Context) error {
	posts, err := s.supabase.ListActiveScheduledPosts(ctx)
	if err != nil {
		return fmt.Errorf("load scheduled posts: %w", err)
	}

	for _, p := range posts {
		if err := s.schedulePost(ctx, p); err != nil {
			log.Printf("schedule post %s (%s): %v", p.Name, p.ID, err)
		}
	}

	s.cron.Start()
	log.Printf("channel scheduler started with %d active posts", len(posts))
	return nil
}

// Stop stops the cron scheduler.
func (s *ChannelScheduler) Stop() {
	s.cron.Stop()
}

// schedulePost adds a scheduled post to the cron scheduler.
func (s *ChannelScheduler) schedulePost(ctx context.Context, p ScheduledPost) error {
	cronExpr := p.CronExpr
	if cronExpr == "" {
		// One-time post at next_run_at
		return s.scheduleOneTime(ctx, p)
	}

	entryID, err := s.cron.AddFunc(cronExpr, func() {
		// Run in background with timeout
		runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := s.runScheduledPost(runCtx, p.ID); err != nil {
			log.Printf("scheduled post %s (%s) failed: %v", p.Name, p.ID, err)
		}
	})
	if err != nil {
		return fmt.Errorf("add cron job: %w", err)
	}

	s.entries[p.ID] = entryID
	return nil
}

// scheduleOneTime schedules a one-time post at next_run_at.
func (s *ChannelScheduler) scheduleOneTime(ctx context.Context, p ScheduledPost) error {
	now := time.Now()
	delay := p.NextRunAt.Sub(now)
	if delay <= 0 {
		// Run immediately
		go func() {
			runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := s.runScheduledPost(runCtx, p.ID); err != nil {
				log.Printf("scheduled post %s (%s) failed: %v", p.Name, p.ID, err)
			}
		}()
		return nil
	}

	// Use cron's @every with a very long interval as a hack for one-time
	// Better: use time.AfterFunc
	time.AfterFunc(delay, func() {
		runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := s.runScheduledPost(runCtx, p.ID); err != nil {
			log.Printf("scheduled post %s (%s) failed: %v", p.Name, p.ID, err)
		}
	})
	return nil
}

// runScheduledPost executes a scheduled post and updates its state.
func (s *ChannelScheduler) runScheduledPost(ctx context.Context, scheduledID int) error {
	// Load the scheduled post (might have been updated)
	p, err := s.supabase.GetScheduledPost(ctx, scheduledID)
	if err != nil {
		return fmt.Errorf("load scheduled post: %w", err)
	}
	if p == nil || p.Status != "active" {
		return nil // deleted or paused
	}

	// Build the post using stored config
	companyID := p.CompanyID

	// Fetch products with filters
	offers, err := s.fetchOffersForScheduled(ctx, p)
	if err != nil {
		return s.markError(ctx, p, fmt.Sprintf("fetch offers: %v", err))
	}
	if len(offers) == 0 {
		return s.markSkipped(ctx, p, "no products matched filters")
	}

	// Resolve targets
	targets, err := s.supabase.ChannelTargetsForCompany(ctx, companyID, 0)
	if err != nil {
		return s.markError(ctx, p, fmt.Sprintf("resolve targets: %v", err))
	}
	// Filter to configured target_chat_ids
	configured := make(map[int64]bool)
	for _, id := range p.TargetChatIDs {
		configured[id] = true
	}
	var activeTargets []ChannelTarget
	for _, t := range targets {
		if configured[t.ChatID] && t.Active {
			activeTargets = append(activeTargets, t)
		}
	}
	if len(activeTargets) == 0 {
		return s.markSkipped(ctx, p, "no active targets configured")
	}

	// Get template if specified
	var tmpl *ChannelTemplate
	if p.TemplateID != "" {
		tmpl, _ = s.supabase.GetChannelTemplate(ctx, p.WorkspaceID, p.TemplateID)
	}

	// Build grouping and inventory configs
	grouping := &ChannelGroupingConfig{}
	if g, err := json.Marshal(p.Grouping); err == nil {
		_ = json.Unmarshal(g, grouping)
	}
	inventory := &ChannelInventoryFilter{}
	if g, err := json.Marshal(p.Inventory); err == nil {
		_ = json.Unmarshal(g, inventory)
	}

	// Build card
	card, err := s.buildCardForScheduled(ctx, p.WorkspaceID, offers, tmpl, grouping, inventory)
	if err != nil {
		return s.markError(ctx, p, fmt.Sprintf("build card: %v", err))
	}

	// Post to all targets
	batchID, err := NewChannelBatchID()
	if err != nil {
		return s.markError(ctx, p, fmt.Sprintf("batch id: %v", err))
	}

	var (
		posted  []string
		failed  []string
	)
	for _, target := range activeTargets {
		messageID, postID, err := s.poster.PostCard(ctx, target, offerIDs(offers), card, batchID, p.CreatedBy)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", channelTargetTitle(target), err))
			continue
		}
		posted = append(posted, fmt.Sprintf("%s (msg %d, rec %s)", channelTargetTitle(target), messageID, postID))
	}

	// Update scheduled post
	now := time.Now()
	nextRun := p.NextRunAt
	if p.CronExpr != "" {
		// For cron, next run is handled by scheduler
		nextRun = time.Now().Add(24 * time.Hour) // rough estimate
	} else {
		// One-time post: mark completed
		p.Status = "completed"
	}

	updates := map[string]any{
		"last_run_at": now,
		"last_batch_id": batchID,
		"status":        p.Status,
		"next_run_at":   nextRun,
		"error_message": "",
	}
	if err := s.supabase.UpdateScheduledPost(ctx, scheduledID, updates); err != nil {
		log.Printf("failed to update scheduled post %d: %v", scheduledID, err)
	}

	if len(posted) == 0 {
		return s.markError(ctx, p, "all targets failed: "+strings.Join(failed, "; "))
	}
	log.Printf("scheduled post %s (%s) posted to %d targets, batch %s", p.Name, scheduledID, len(posted), batchID)
	return nil
}

// fetchOffersForScheduled loads offers for a scheduled post.
func (s *ChannelScheduler) fetchOffersForScheduled(ctx context.Context, p *ScheduledPost) ([]Offer, error) {
	var grouping ChannelGroupingConfig
	if g, err := json.Marshal(p.Grouping); err == nil {
		_ = json.Unmarshal(g, &grouping)
	}
	var inventory ChannelInventoryFilter
	if g, err := json.Marshal(p.Inventory); err == nil {
		_ = json.Unmarshal(g, &inventory)
	}

	var filters ProductQuery
	if f, err := json.Marshal(p.Filters); err == nil {
		_ = json.Unmarshal(f, &filters)
	}
	filters.WorkspaceID = p.WorkspaceID
	filters.Limit = 50

	if grouping.ByField != "" {
		result, err := s.supabase.ListApprovedOffersGrouped(ctx, p.WorkspaceID, p.CompanyID, 50, grouping, inventory)
		if err != nil {
			return nil, err
		}
		var offers []Offer
		for _, grp := range result.Groups {
			offers = append(offers, grp.Offers...)
		}
		return offers, nil
	}
	return s.supabase.ListApprovedOffersFiltered(ctx, p.WorkspaceID, p.CompanyID, 50, inventory)
}

// buildCardForScheduled builds a ChannelCard for a scheduled post.
func (s *ChannelScheduler) buildCardForScheduled(ctx context.Context, workspaceID string, offers []Offer, tmpl *ChannelTemplate, grouping *ChannelGroupingConfig, inventory *ChannelInventoryFilter) (ChannelCard, error) {
	if len(offers) == 0 {
		return ChannelCard{}, errors.New("no offers")
	}

	var body string
	if tmpl != nil {
		body = renderChannelBodyWithTemplate(offers, tmpl.Config, nil, nil)
	} else {
		body = renderChannelBody(offers)
	}

	// Get company profile for contact info
	importerID := offers[0].CompanyID
	profile, _ := s.supabase.LoadCompanyProfile(context.Background(), offers[0].CompanyID, importerID)
	if contact := renderChannelContact(profile); contact != "" {
		body += "\n\n" + contact
	}

	card := ChannelCard{Text: body, Caption: body}

	ids := make([]string, 0, len(offers))
	for _, o := range offers {
		ids = append(ids, o.MedicineID)
	}

	if profile != nil && strings.TrimSpace(profile.Website) != "" {
		link := strings.TrimSpace(profile.Website)
		if !strings.Contains(link, "://") {
			link = "https://" + link
		}
		card.Buttons = []ChannelURLButton{{Text: "🌐 Visit supplier", URL: link}}
	}
	return ChannelCard{Text: body, Caption: body}, nil
}

// offerIDs extracts medicine IDs from offers.
func offerIDs(offers []Offer) []string {
	ids := make([]string, 0, len(offers))
	for _, o := range offers {
		ids = append(ids, o.MedicineID)
	}
	return ids
}

// channelTargetTitle returns a display title for a channel target.
func channelTargetTitle(t ChannelTarget) string {
	if title := strings.TrimSpace(t.Title); title != "" {
		return title
	}
	return fmt.Sprintf("Chat %d", t.ChatID)
}

// markError marks a scheduled post as errored.
func (s *ChannelScheduler) markError(ctx context.Context, p *ScheduledPost, msg string) error {
	updates := map[string]any{
		"status":         "error",
		"error_message":  msg,
		"last_run_at":    time.Now(),
	}
	return s.supabase.UpdateScheduledPost(ctx, p.ID, updates)
}

// markSkipped marks a scheduled post as skipped (no products).
func (s *ChannelScheduler) markSkipped(ctx context.Context, p *ScheduledPost, msg string) error {
	updates := map[string]any{
		"last_run_at":    time.Now(),
		"error_message":  "skipped: " + msg,
	}
	return s.supabase.UpdateScheduledPost(ctx, p.ID, updates)
}

// Reload reloads the schedule (e.g., after config changes).
func (s *ChannelScheduler) Reload(ctx context.Context) error {
	// Clear existing entries
	for _, id := range s.entries {
		s.cron.Remove(id)
	}
	s.entries = make(map[int]cron.EntryID)

	posts, err := s.supabase.ListActiveScheduledPosts(ctx)
	if err != nil {
		return err
	}
	for _, p := range posts {
		_ = s.schedulePost(ctx, p)
	}
	return nil
}

// ScheduledPost represents a scheduled channel post.
type ScheduledPost struct {
	ID              int
	WorkspaceID     string
	CompanyID       string
	TemplateID      string
	Name            string
	TargetChatIDs   []int64
	Filters         json.RawMessage
	Grouping        json.RawMessage
	Inventory       json.RawMessage
	CronExpr        string
	Timezone        string
	Status          string
	NextRunAt       time.Time
	LastRunAt       *time.Time
	LastBatchID     string
	ErrorMessage    string
	CreatedBy       int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ListActiveScheduledPosts returns all active scheduled posts.
func (c *SupabaseClient) ListActiveScheduledPosts(ctx context.Context) ([]ScheduledPost, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, workspace_id::text, company_id::text, template_id::text, name,
		       target_chat_ids, filters, grouping, inventory, cron_expr, timezone,
		       status, next_run_at, last_run_at, last_batch_id::text, error_message,
		       created_by, created_at, updated_at
		  FROM channel_scheduled_posts
		 WHERE status = 'active'
		 ORDER BY next_run_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ScheduledPost
	for rows.Next() {
		var p ScheduledPost
		if err := rows.Scan(&p.ID, &p.WorkspaceID, &p.CompanyID, &p.TemplateID, &p.Name,
			&p.TargetChatIDs, &p.Filters, &p.Grouping, &p.Inventory, &p.CronExpr, &p.Timezone,
			&p.Status, &p.NextRunAt, &p.LastRunAt, &p.LastBatchID, &p.ErrorMessage,
			&p.CreatedBy, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetScheduledPost returns a scheduled post by ID.
func (c *SupabaseClient) GetScheduledPost(ctx context.Context, id int) (*ScheduledPost, error) {
	var p ScheduledPost
	err := c.pool.QueryRow(ctx, `
		SELECT id, workspace_id::text, company_id::text, template_id::text, name,
		       target_chat_ids, filters, grouping, inventory, cron_expr, timezone,
		       status, next_run_at, last_run_at, last_batch_id::text, error_message,
		       created_by, created_at, updated_at
		  FROM channel_scheduled_posts
		 WHERE id = $1
	`, id).Scan(&p.ID, &p.WorkspaceID, &p.CompanyID, &p.TemplateID, &p.Name,
		&p.TargetChatIDs, &p.Filters, &p.Grouping, &p.Inventory, &p.CronExpr, &p.Timezone,
		&p.Status, &p.NextRunAt, &p.LastRunAt, &p.LastBatchID, &p.ErrorMessage,
		&p.CreatedBy, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// UpdateScheduledPost updates a scheduled post.
func (c *SupabaseClient) UpdateScheduledPost(ctx context.Context, id int, updates map[string]any) error {
	if len(updates) == 0 {
		return nil
	}
	sets := []string{}
	args := []any{id}
	argIdx := 2
	for k, v := range updates {
		sets = append(sets, fmt.Sprintf("%s = $%d", k, argIdx))
		args = append(args, v)
	}
	argIdx++
	sets = append(sets, "updated_at = now()")
	query := fmt.Sprintf(`
		UPDATE channel_scheduled_posts
		   SET %s
		 WHERE id = $1
	`, strings.Join(sets, ", "))
	_, err := c.pool.Exec(ctx, query, args...)
	return err
}

// CreateScheduledPost creates a new scheduled post.
func (c *SupabaseClient) CreateScheduledPost(ctx context.Context, p *ScheduledPost) (int, error) {
	filters, _ := json.Marshal(p.Filters)
	grouping, _ := json.Marshal(p.Grouping)
	inventory, _ := json.Marshal(p.Inventory)

	var id int
	err := c.pool.QueryRow(ctx, `
		INSERT INTO channel_scheduled_posts
		    (workspace_id, company_id, template_id, name, target_chat_ids,
		     filters, grouping, inventory, cron_expr, timezone, status,
		     next_run_at, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id
	`, p.WorkspaceID, p.CompanyID, p.TemplateID, p.Name, p.TargetChatIDs,
		filters, grouping, inventory, p.CronExpr, p.Timezone,
		p.Status, p.NextRunAt, p.CreatedBy).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, nil
}

// DeleteScheduledPost deletes a scheduled post.
func (c *SupabaseClient) DeleteScheduledPost(ctx context.Context, id int) error {
	tag, err := c.pool.Exec(ctx, `DELETE FROM channel_scheduled_posts WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}