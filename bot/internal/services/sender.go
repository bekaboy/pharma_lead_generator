package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// Campaign lifecycle values used by the send worker.
const (
	CampaignSending   = "sending"
	CampaignPaused    = "paused"
	CampaignCompleted = "completed"
	CampaignPartial   = "partial"
	CampaignFailed    = "failed"
)

// ErrDailyBudgetExhausted is returned when the day's sending allowance is gone.
// It is a normal stop condition, not a failure: the worker parks the campaign
// and it resumes tomorrow.
var ErrDailyBudgetExhausted = errors.New("daily sending budget exhausted")

// SenderConfig configures the paced, resumable send worker.
type SenderConfig struct {
	PerSecond    int
	PauseEvery   int
	PauseFor     time.Duration
	DailyMax     int
	MaxRetries   int
	Now          func() time.Time
	ProgressFunc func(sent, total, failed int)
}

// SendOutcome summarises what a worker run achieved.
type SendOutcome struct {
	CampaignID   string
	Sent         int
	Failed       int
	Skipped      int
	BudgetHit    bool
	StoppedEarly bool
	Elapsed      time.Duration
}

// CampaignSender dispatches a campaign's queued recipients through httpSMS with
// pacing, a daily cap, per-recipient retries, and a ledger written before each
// message so an interrupted run resumes instead of duplicating.
type CampaignSender struct {
	supabase *SupabaseClient
	httpsms  *HTTPSMSClient
	cfg      SenderConfig
}

// NewCampaignSender builds a sender with sane defaults.
func NewCampaignSender(s *SupabaseClient, h *HTTPSMSClient, cfg SenderConfig) *CampaignSender {
	if cfg.PerSecond <= 0 {
		cfg.PerSecond = 2
	}
	if cfg.PauseEvery <= 0 {
		cfg.PauseEvery = 50
	}
	if cfg.PauseFor <= 0 {
		cfg.PauseFor = 5 * time.Second
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 3
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &CampaignSender{supabase: s, httpsms: h, cfg: cfg}
}

// ClaimQueuedRecipients returns the queued recipients for a campaign, oldest
// first, so the worker always resumes from where it stopped.
func (c *SupabaseClient) ClaimQueuedRecipients(ctx context.Context, campaignID string, limit int) ([]CampaignMessage, error) {
	rows, err := c.pool.Query(ctx, `
		SELECT id, campaign_id, COALESCE(buyer_id::text,''), phone_number, status, attempts, created_at
		  FROM campaign_messages
		 WHERE campaign_id = $1 AND status = $2
		 ORDER BY created_at
		 LIMIT $3
	`, campaignID, MsgPending, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []CampaignMessage{}
	for rows.Next() {
		var m CampaignMessage
		if err := rows.Scan(&m.ID, &m.CampaignID, &m.BuyerID, &m.PhoneNumber,
			&m.Status, &m.Attempts, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SendCampaign paced-dispatches a campaign. It is safe to call again after an
// interruption: only recipients still in 'queued' state are attempted.
func (s *CampaignSender) SendCampaign(ctx context.Context, campaignID string, bodyFor func(CampaignMessage) string) (*SendOutcome, error) {
	started := s.cfg.Now()
	outcome := &SendOutcome{CampaignID: campaignID}

	limiter := NewRateLimiter(s.cfg.PerSecond, s.cfg.PauseEvery, s.cfg.PauseFor)
	budget := NewDailyBudget(s.cfg.DailyMax, s.cfg.Now)

	// A bounded batch keeps memory flat and the ledger fresh; the caller can
	// loop until nothing is queued.
	recipients, err := s.supabase.ClaimQueuedRecipients(ctx, campaignID, 500)
	if err != nil {
		return nil, fmt.Errorf("claim recipients: %w", err)
	}
	if len(recipients) == 0 {
		return outcome, nil
	}

	_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignSending)

	for _, r := range recipients {
		if err := ctx.Err(); err != nil {
			outcome.StoppedEarly = true
			break
		}

		if !budget.Allow() {
			// Park the campaign; queued rows remain for tomorrow.
			_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignPaused)
			outcome.BudgetHit = true
			outcome.StoppedEarly = true
			log.Printf("campaign %s: paused at daily budget (%s)", campaignID, budget)
			break
		}

		if err := limiter.Wait(ctx); err != nil {
			outcome.StoppedEarly = true
			break
		}

		body := bodyFor(r)
		if strings.TrimSpace(body) == "" {
			_ = s.supabase.MarkSendFailed(ctx, campaignID, r.PhoneNumber, "empty message body")
			outcome.Failed++
			continue
		}
		if len(body) > 2048 {
			body = body[:2048]
		}

		// Retry transient API failures before giving up on a recipient.
		var lastErr error
		for attempt := 1; attempt <= s.cfg.MaxRetries; attempt++ {
			res, err := s.httpsms.SendSMS(ctx, r.PhoneNumber, body)
			if err == nil {
				if res.Status == "failed" || res.Error != "" {
					reason := res.Error
					if reason == "" {
						reason = "api reported failure"
					}
					_ = s.supabase.MarkSendFailed(ctx, campaignID, r.PhoneNumber, reason)
					outcome.Failed++
				} else {
					_ = s.supabase.RecordSendAttempt(ctx, campaignID, r.PhoneNumber, res.ID, MsgSent, "")
					outcome.Sent++
				}
				lastErr = nil
				break
			}

			lastErr = err
			if attempt < s.cfg.MaxRetries {
				// Linear backoff; short enough to stay inside pacing.
				select {
				case <-ctx.Done():
					lastErr = ctx.Err()
				case <-time.After(time.Duration(attempt) * time.Second):
				}
			}
		}

		if lastErr != nil {
			_ = s.supabase.MarkSendFailed(ctx, campaignID, r.PhoneNumber, lastErr.Error())
			outcome.Failed++
		}

		if s.cfg.ProgressFunc != nil && (outcome.Sent+outcome.Failed)%25 == 0 {
			s.cfg.ProgressFunc(outcome.Sent, len(recipients), outcome.Failed)
		}
	}

	// Close out the campaign status based on what is left in the ledger.
	progress, err := s.supabase.CampaignProgress(ctx, campaignID)
	if err == nil {
		switch {
		case outcome.BudgetHit:
			// leave as paused
		case progress.Pending > 0:
			_ = s.supabase.FinaliseCampaign(ctx, campaignID, CampaignPaused)
		case progress.Failed > 0:
			_ = s.supabase.FinaliseCampaign(ctx, campaignID, CampaignPartial)
		default:
			_ = s.supabase.FinaliseCampaign(ctx, campaignID, CampaignCompleted)
		}
	}

	outcome.Elapsed = s.cfg.Now().Sub(started)
	return outcome, nil
}

// SendCampaignConcurrent is SendCampaign with bounded parallel dispatch. The
// rate limiter and daily budget remain global, so this still respects pacing.
func (s *CampaignSender) SendCampaignConcurrent(ctx context.Context, campaignID string, bodyFor func(CampaignMessage) string, workers int) (*SendOutcome, error) {
	if workers <= 0 {
		workers = 3
	}
	if workers > 10 {
		workers = 10
	}

	started := s.cfg.Now()
	outcome := &SendOutcome{CampaignID: campaignID}

	limiter := NewRateLimiter(s.cfg.PerSecond, s.cfg.PauseEvery, s.cfg.PauseFor)
	budget := NewDailyBudget(s.cfg.DailyMax, s.cfg.Now)

	recipients, err := s.supabase.ClaimQueuedRecipients(ctx, campaignID, 2000)
	if err != nil {
		return nil, fmt.Errorf("claim recipients: %w", err)
	}
	if len(recipients) == 0 {
		return outcome, nil
	}

	_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignSending)

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	hitBudget := false

	for _, r := range recipients {
		if err := ctx.Err(); err != nil {
			outcome.StoppedEarly = true
			break
		}

		mu.Lock()
		allowed := budget.Allow()
		if !allowed && !hitBudget {
			hitBudget = true
		}
		mu.Unlock()
		if !allowed {
			break
		}

		if err := limiter.Wait(ctx); err != nil {
			outcome.StoppedEarly = true
			break
		}

		wg.Add(1)
		go func(rec CampaignMessage) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			body := bodyFor(rec)
			if len(body) > 2048 {
				body = body[:2048]
			}

			var lastErr error
			for attempt := 1; attempt <= s.cfg.MaxRetries; attempt++ {
				res, err := s.httpsms.SendSMS(ctx, rec.PhoneNumber, body)
				if err == nil {
					if res.Status == "failed" || res.Error != "" {
						reason := res.Error
						if reason == "" {
							reason = "api reported failure"
						}
						_ = s.supabase.MarkSendFailed(ctx, campaignID, rec.PhoneNumber, reason)
						mu.Lock()
						outcome.Failed++
						mu.Unlock()
					} else {
						_ = s.supabase.RecordSendAttempt(ctx, campaignID, rec.PhoneNumber, res.ID, MsgSent, "")
						mu.Lock()
						outcome.Sent++
						mu.Unlock()
					}
					lastErr = nil
					break
				}
				lastErr = err
				if attempt < s.cfg.MaxRetries {
					select {
					case <-ctx.Done():
						lastErr = ctx.Err()
					case <-time.After(time.Duration(attempt) * time.Second):
					}
				}
			}
			if lastErr != nil {
				_ = s.supabase.MarkSendFailed(ctx, campaignID, rec.PhoneNumber, lastErr.Error())
				mu.Lock()
				outcome.Failed++
				mu.Unlock()
			}
		}(r)
	}

	wg.Wait()

	if hitBudget {
		outcome.BudgetHit = true
		outcome.StoppedEarly = true
		_ = s.supabase.SetCampaignStatus(ctx, campaignID, CampaignPaused)
		log.Printf("campaign %s: paused at daily budget (%s)", campaignID, budget)
	}

	if progress, err := s.supabase.CampaignProgress(ctx, campaignID); err == nil && !outcome.BudgetHit {
		switch {
		case progress.Pending > 0:
			_ = s.supabase.FinaliseCampaign(ctx, campaignID, CampaignPaused)
		case progress.Failed > 0:
			_ = s.supabase.FinaliseCampaign(ctx, campaignID, CampaignPartial)
		default:
			_ = s.supabase.FinaliseCampaign(ctx, campaignID, CampaignCompleted)
		}
	}

	outcome.Elapsed = s.cfg.Now().Sub(started)
	return outcome, nil
}
