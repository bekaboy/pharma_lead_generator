package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Approving organisations.
//
// The lifecycle actions existed but were reachable only by typing
// "/org <code> status active", which put the syntax back in front of the
// operator at the exact moment a decision needed making. Worse, a new
// organisation is created pending, so the very first thing an operator does
// after onboarding is discover they cannot approve it from the interface.
//
// A pending organisation is also the one state that blocks a customer-facing
// flow: the owner is told to wait, and "wait" is only resolved by an admin
// pressing something.

// renderPending lists organisations awaiting approval.
//
// It is reachable from the dashboard only when there is something to decide,
// so the button does not appear to have nothing behind it.
func (h *AdminHandler) renderPending(c tb.Context, ctx context.Context) error {
	return h.renderPendingWithNotice(c, ctx, "")
}

// renderPendingWithNotice leads with the decision just taken, so the operator
// sees the outcome acknowledged before the next decision.
func (h *AdminHandler) renderPendingWithNotice(c tb.Context, ctx context.Context, notice string) error {
	return h.renderPendingPage(c, ctx, notice, 0)
}

func (h *AdminHandler) renderPendingPage(c tb.Context, ctx context.Context, notice string, offset int) error {
	if offset < 0 {
		offset = 0
	}
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: h.workspaceID(c),
		Status:      services.CompanyPending, Offset: offset, Limit: services.DefaultPageSize,
	})
	if err != nil {
		return Screen{
			Text:   "❌ Could not load pending organisations.",
			Markup: errorButtons(dashPending),
		}.Send(c)
	}

	if page.Empty() {
		if offset > 0 {
			return h.renderPendingPage(c, ctx, notice, 0)
		}
		return c.Send("✅ *No organisations are waiting.*\n\nEverything has been reviewed.",
			inlineRows(
				[]tb.Btn{{Text: "🏢 Organisations", Data: dashOrgs}},
				backRow(),
			), tb.ModeMarkdown)
	}

	var body strings.Builder
	if notice != "" {
		fmt.Fprintf(&body, "%s\n\n", notice)
	}
	fmt.Fprintf(&body, "⏳ *%d waiting for approval* — %s\n\n", page.Total, page.Range())
	for _, o := range page.Items {
		line := fmt.Sprintf("*%s*\n   `%s`", escapeMD(o.Name), services.ShortID(o.ID))
		line += fmt.Sprintf("\n   %d products · %d contacts", o.ProductCount, o.ContactCount)
		if !o.HasLicense {
			line += " · 📄 no licence"
		}
		body.WriteString(line + "\n\n")
	}

	return c.Send(body.String()+"Approving lets the owner manage their catalogue.",
		pendingMarkup(page.Items, offset, page.HasPrev(), page.HasNext()), tb.ModeMarkdown)
}

func pendingMarkup(items []services.CompanySummary, offset int, hasPrev, hasNext bool) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	for _, o := range items {
		inlineRow(m, tb.Btn{
			Text: "🔎 Review " + truncateLabel(o.Name),
			Data: "orgr:" + services.ShortID(o.ID),
		})
	}
	var nav []tb.Btn
	if hasPrev {
		prev := offset - services.DefaultPageSize
		if prev < 0 {
			prev = 0
		}
		nav = append(nav, tb.Btn{Text: "◀ Prev", Data: fmt.Sprintf("pend:%d", prev)})
	}
	if hasNext {
		nav = append(nav, tb.Btn{Text: "Next ▶", Data: fmt.Sprintf("pend:%d", offset+services.DefaultPageSize)})
	}
	if len(nav) > 0 {
		inlineRow(m, nav...)
	}
	inlineRow(m,
		tb.Btn{Text: "🏢 All organisations", Data: dashOrgs},
		homeButton(),
	)
	return m
}

// handleApprovalReviewCallback opens the detailed review card.
//
// The pending list used to put Approve and Reject directly on the row, so the
// decision was one tap away from a summary that did not show the permit, the
// TIN or the address. Reviewing now means seeing what is being approved first.
func (h *AdminHandler) handleApprovalReviewCallback(c tb.Context, data string) error {
	ctx := context.Background()
	short := strings.TrimPrefix(data, "orgr:")
	if short == data {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Organisation not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	profile, err := h.supabase.LoadCompanyProfile(ctx, h.workspaceID(c), comp.ID)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Could not load details", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}

	short = services.ShortID(profile.ID)
	orgType := services.OrgTypeLabel(profile.OrgType)
	if orgType == "" {
		orgType = "not set"
	}
	licence := "missing"
	if profile.LicenseMediaID != nil && strings.TrimSpace(*profile.LicenseMediaID) != "" {
		licence = "attached"
	}
	valueOrMissing := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return "_not set_"
		}
		return escapeMD(v)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🔎 *Review — %s*\n", escapeMD(profile.Name))
	fmt.Fprintf(&sb, "ID: `%s` · %s\n\n", short, statusLabel(profile.Status))
	fmt.Fprintf(&sb, "Type: %s\n", escapeMD(orgType))
	fmt.Fprintf(&sb, "TIN: %s\n", valueOrMissing(profile.TINNumber))
	fmt.Fprintf(&sb, "Address: %s\n", valueOrMissing(profile.Address))
	fmt.Fprintf(&sb, "Phone: %s\n", valueOrMissing(profile.Phone))
	fmt.Fprintf(&sb, "\n📄 Licence: %s\n", licence)
	fmt.Fprintf(&sb, "\n📦 Products: %d · 👥 Contacts: %d\n",
		profile.ProductCount, profile.ContactCount)
	fmt.Fprintf(&sb, "\nCreated: %s", profile.CreatedAt.Format("02 Jan 2006"))

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✅ Approve", Data: "appr:" + short},
		tb.Btn{Text: "❌ Reject", Data: "rej:" + short},
	)
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit details", Data: "orge:" + short + ":menu"},
		tb.Btn{Text: "📄 Licence", Data: "org:" + short + ":lic"},
	)
	inlineRow(markup,
		tb.Btn{Text: "↩ Back to queue", Data: dashPending},
		homeButton(),
	)
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

// handleApprovalCallback applies a decision from the pending list.
func (h *AdminHandler) handleApprovalCallback(c tb.Context, data string) error {
	ctx := context.Background()

	action := "appr"
	short := strings.TrimPrefix(data, "appr:")
	if strings.HasPrefix(data, "rej:") {
		action = "rej"
		short = strings.TrimPrefix(data, "rej:")
	}

	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), short)
	if err != nil {
		return c.Respond(&tb.CallbackResponse{
			Text: "That organisation is no longer available", ShowAlert: true,
		})
	}

	// Rejection is reversible and the organisation stays on file, so it is not
	// confirmed twice; a single tap is enough. The status is a normal field.
	status := services.CompanyActive
	verb := "✅ Approved"
	if action == "rej" {
		status = services.CompanySuspended
		verb = "❌ Rejected"
	}

	if err := h.supabase.SetCompanyStatus(ctx, comp.ID, status, c.Sender().ID); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Respond(&tb.CallbackResponse{Text: "No such organisation", ShowAlert: true})
		}
		return c.Respond(&tb.CallbackResponse{
			Text: "Could not update: " + err.Error(), ShowAlert: true,
		})
	}

	if err := c.Respond(&tb.CallbackResponse{Text: verb, ShowAlert: true}); err != nil {
		return err
	}

	// The applicant is told, so an admin decision never leaves the owner
	// waiting with no idea what happened.
	h.notifyOwner(ctx, comp, status)

	// Return to the remaining queue rather than dumping the operator back at the
	// dashboard: approving three organisations in a row should not mean three
	// navigations.
	return h.renderPendingWithNotice(c, ctx, fmt.Sprintf("%s *%s*", verb, escapeMD(comp.Name)))
}
