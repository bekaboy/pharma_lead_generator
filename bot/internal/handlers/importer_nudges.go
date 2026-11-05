package handlers

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

func importerNudgeMarkup() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "✅ No changes", Data: "own:nudge:no"},
		tb.Btn{Text: "✏️ Update", Data: "own:nudge:yes"},
	)
	return m
}

// sendImporterNudge asks one importer whether its catalogue is still current.
// It is shared by the admin button and the monthly sweep so the wording cannot
// diverge. manual controls whether a recent nudge is ignored.
func (h *AdminHandler) sendImporterNudge(ctx context.Context, workspaceID, companyID string, actor int64, manual bool) error {
	profile, err := h.supabase.LoadCompanyProfile(ctx, workspaceID, companyID)
	if err != nil {
		return err
	}
	if profile.OrgType != services.OrgTypeImport {
		return fmt.Errorf("only importers can be nudged")
	}
	if profile.TelegramChatID == 0 {
		return fmt.Errorf("that importer has not linked Telegram yet")
	}
	if !manual {
		if last, err := h.supabase.LastNudgeAt(ctx, workspaceID, companyID); err != nil {
			return err
		} else if last != nil && time.Since(*last) < h.cfg.ImporterNudgeInterval() {
			return nil
		}
	}

	_, err = h.bot.Send(tb.ChatID(profile.TelegramChatID),
		"👋 *Any price or stock changes?*\n\n"+
			"If your catalogue is still current, tap *No changes*. "+
			"Otherwise tap *Update* and fix the products that moved.",
		importerNudgeMarkup(), tb.ModeMarkdown)
	if err != nil {
		return err
	}
	h.supabase.RecordImporterNudge(ctx, workspaceID, companyID, actor)
	log.Printf("importer nudge: sent to %s (%s)", services.ShortID(companyID), profile.Name)
	return nil
}

// handleNudgeReply serves the importer's own:nudge:no / own:nudge:yes buttons.
func (h *ImporterHandler) handleNudgeReply(c tb.Context, profile *services.CompanyProfile, update bool) error {
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	if update {
		return h.showList(c, profile, "", 0)
	}
	if err := h.supabase.MarkImporterVerified(context.Background(), profile.ID, c.Sender().ID); err != nil {
		return c.Send("Could not record that. Please try again.")
	}
	return c.Send("✅ Thanks — your catalogue is marked as current.", importerBackButton())
}

// StartNudgeScheduler asks stale importers to confirm their catalogue. It runs
// in-process because free Render has no cron, and the audit row keeps it from
// repeating within IMPORTER_NUDGE_DAYS after a restart.
func (h *AdminHandler) StartNudgeScheduler(ctx context.Context) {
	interval := h.cfg.ImporterNudgeInterval()
	if interval == 0 {
		return
	}
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		h.runNudgeSweep(ctx, interval)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *AdminHandler) runNudgeSweep(ctx context.Context, interval time.Duration) {
	spaces, err := h.supabase.ListWorkspaces(ctx)
	if err != nil {
		log.Printf("importer nudges: could not list workspaces: %v", err)
		return
	}
	for _, w := range spaces {
		stale, err := h.supabase.StaleImporters(ctx, w.ID, interval, 50)
		if err != nil {
			log.Printf("importer nudges %s: could not list stale importers: %v", w.Name, err)
			continue
		}
		for _, imp := range stale {
			if err := h.sendImporterNudge(ctx, w.ID, imp.ID, 0, false); err != nil {
				log.Printf("importer nudges %s: %s: %v", w.Name, services.ShortID(imp.ID), err)
			}
		}
	}
}
