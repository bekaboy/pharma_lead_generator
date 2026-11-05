package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// The importer's company is the security boundary. This exercises the whole
// self-service loop against the real schema: submit, approve, commercial edit
// keeping the approval, identity edit returning it to review, and pause hiding
// the catalogue.
func TestImporterSelfServiceBoundaries(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	otherID := createLiveCompany(t, c, "zz-importer-other")
	companyID := createLiveCompany(t, c, "zz-importer")

	for _, id := range []string{companyID, otherID} {
		if _, err := c.Pool().Exec(ctx,
			`UPDATE companies SET org_type = 'import' WHERE id = $1`, id); err != nil {
			t.Fatalf("mark importer: %v", err)
		}
	}

	suffix := time.Now().UnixNano()
	created, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:       companyID,
		Name:            fmt.Sprintf("Zz Self Service %d", suffix),
		Price:           10,
		StockQty:        5,
		ProductType:     ProductTypeMedicine,
		Strength:        "500mg",
		PromotionStatus: PromotionSubmitted,
	}, 1)
	if err != nil {
		t.Fatalf("create submitted product: %v", err)
	}

	var status string
	var requestedAt *time.Time
	if err := c.Pool().QueryRow(ctx,
		`SELECT promotion_status, promotion_requested_at FROM medicines WHERE id = $1`,
		created.ID).Scan(&status, &requestedAt); err != nil {
		t.Fatalf("read created product: %v", err)
	}
	if status != PromotionSubmitted || requestedAt == nil {
		t.Fatalf("importer product must start submitted and timestamped: status=%q requested=%v", status, requestedAt)
	}

	// Another importer can never decide this product, even with its id.
	if err := c.SetProductPromotionStatus(ctx, otherID, created.ID, PromotionApproved, "", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-company approval must be refused, got %v", err)
	}

	if err := c.SetProductPromotionStatus(ctx, companyID, created.ID, PromotionApproved, "", 1); err != nil {
		t.Fatalf("approve own product: %v", err)
	}

	// A price edit is a commercial correction and must stay approved.
	if _, err := c.UpdateProduct(ctx, companyID, created.ID, 1, map[string]string{"price": "12.5"}); err != nil {
		t.Fatalf("price edit: %v", err)
	}
	if status = productStatus(t, c, created.ID); status != PromotionApproved {
		t.Fatalf("price edit must stay approved, got %q", status)
	}

	// Changing what the product is invalidates the approval.
	if _, err := c.UpdateProduct(ctx, companyID, created.ID, 1, map[string]string{"strength": "999mg"}); err != nil {
		t.Fatalf("identity edit: %v", err)
	}
	if status = productStatus(t, c, created.ID); status != PromotionSubmitted {
		t.Fatalf("identity edit must return to submitted, got %q", status)
	}
	if err := c.Pool().QueryRow(ctx,
		`SELECT promotion_requested_at FROM medicines WHERE id = $1`, created.ID).Scan(&requestedAt); err != nil {
		t.Fatalf("read requested_at: %v", err)
	}
	if requestedAt == nil {
		t.Fatal("identity edit must stamp promotion_requested_at")
	}

	if err := c.SetProductPromotionStatus(ctx, companyID, created.ID, PromotionApproved, "", 1); err != nil {
		t.Fatalf("re-approve: %v", err)
	}

	// An admin correcting a draft must not accidentally queue it for review.
	draft, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:   companyID,
		Name:        fmt.Sprintf("Zz Draft %d", suffix),
		ProductType: ProductTypeMedicine,
		Strength:    "250mg",
	}, 1)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if _, err := c.UpdateProduct(ctx, companyID, draft.ID, 1, map[string]string{"strength": "500mg"}); err != nil {
		t.Fatalf("draft identity edit: %v", err)
	}
	if status = productStatus(t, c, draft.ID); status != PromotionDraft {
		t.Fatalf("draft identity edit must stay draft, got %q", status)
	}

	// Pausing is reversible and takes the product out of the buyer offers feed.
	if !offersContain(t, c, companyID, created.ID) {
		t.Fatal("approved importer product should appear in approved offers")
	}
	if err := c.SetPromotionsPaused(ctx, companyID, true); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if offersContain(t, c, companyID, created.ID) {
		t.Fatal("paused importer must not appear in approved offers")
	}
	profile, err := c.LoadCompanyProfile(ctx, liveWorkspaceID(t, c), companyID)
	if err != nil {
		t.Fatalf("load profile: %v", err)
	}
	if !profile.PromotionsPaused {
		t.Fatal("profile must report promotions_paused")
	}
	if err := c.SetPromotionsPaused(ctx, companyID, false); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !offersContain(t, c, companyID, created.ID) {
		t.Fatal("resumed importer must return to approved offers")
	}
}

func productStatus(t *testing.T, c *SupabaseClient, id string) string {
	t.Helper()
	var status string
	if err := c.Pool().QueryRow(context.Background(),
		`SELECT promotion_status FROM medicines WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	return status
}

func offersContain(t *testing.T, c *SupabaseClient, importerID, productID string) bool {
	t.Helper()
	offers, err := c.ListApprovedOffers(context.Background(), liveWorkspaceID(t, c), importerID, 50)
	if err != nil {
		t.Fatalf("list offers: %v", err)
	}
	for _, o := range offers {
		if o.MedicineID == productID {
			return true
		}
	}
	return false
}

// Invite tokens are bearer credentials: single use, expiring, and refused when
// the organisation is already bound to a different chat.
func TestOrgInviteConsume(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-org-invite")
	otherID := createLiveCompany(t, c, "zz-org-invite-other")
	expiredID := createLiveCompany(t, c, "zz-org-invite-expired")
	for _, id := range []string{companyID, otherID, expiredID} {
		if _, err := c.Pool().Exec(ctx,
			`UPDATE companies SET org_type = 'import' WHERE id = $1`, id); err != nil {
			t.Fatalf("mark importer: %v", err)
		}
	}

	chatID := time.Now().UnixNano()
	token, expires, err := c.NewOrgInvite(ctx, companyID, 1)
	if err != nil {
		t.Fatalf("new invite: %v", err)
	}
	if token == "" || time.Until(expires) < 6*24*time.Hour {
		t.Fatalf("invite token/expiry wrong: %q %v", token, expires)
	}

	if _, err := c.ConsumeOrgInvite(ctx, token, chatID); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	profile, err := c.LoadCompanyProfile(ctx, liveWorkspaceID(t, c), companyID)
	if err != nil || profile.TelegramChatID != chatID {
		t.Fatalf("company not bound: %v chat=%d", err, profile.TelegramChatID)
	}
	if _, err := c.ConsumeOrgInvite(ctx, token, chatID); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("replay must be refused, got %v", err)
	}

	// Two live invites for the same org: the first binds, the second must not
	// be able to move the org to another chat.
	secondA, _, err := c.NewOrgInvite(ctx, otherID, 1)
	if err != nil {
		t.Fatalf("second invite: %v", err)
	}
	secondB, _, err := c.NewOrgInvite(ctx, otherID, 1)
	if err != nil {
		t.Fatalf("third invite: %v", err)
	}
	if _, err := c.ConsumeOrgInvite(ctx, secondA, chatID+1); err != nil {
		t.Fatalf("consume second: %v", err)
	}
	if _, err := c.ConsumeOrgInvite(ctx, secondB, chatID+2); !errors.Is(err, ErrCompanyBound) {
		t.Fatalf("bound company must refuse another chat, got %v", err)
	}
	if _, _, err := c.NewOrgInvite(ctx, otherID, 1); err == nil {
		t.Fatal("a bound company must not get another invite")
	}

	// Expired tokens are indistinguishable from unknown ones.
	fresh, _, err := c.NewOrgInvite(ctx, expiredID, 1)
	if err != nil {
		t.Fatalf("fresh invite: %v", err)
	}
	if _, err := c.Pool().Exec(ctx,
		`UPDATE org_invites SET expires_at = now() - interval '1 hour' WHERE token_hash = $1`,
		hashInvite(fresh)); err != nil {
		t.Fatalf("expire invite: %v", err)
	}
	if _, err := c.ConsumeOrgInvite(ctx, fresh, chatID+3); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expired invite must be refused, got %v", err)
	}

	// A wholesaler is not an importer and must never be bound by this path.
	wholesaleID := createLiveCompany(t, c, "zz-org-invite-wholesale")
	if _, _, err := c.NewOrgInvite(ctx, wholesaleID, 1); err == nil {
		t.Fatal("wholesale organisation must not get an importer invite")
	}
}

// The admin → importer → admin round trip: every transition and every write is
// audited.
func TestPromotionTransitions(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-promotions")
	otherID := createLiveCompany(t, c, "zz-promotions-other")
	for _, id := range []string{companyID, otherID} {
		if _, err := c.Pool().Exec(ctx, `UPDATE companies SET org_type = 'import' WHERE id = $1`, id); err != nil {
			t.Fatalf("mark importer: %v", err)
		}
	}

	created, err := c.CreateProduct(ctx, NewProduct{
		CompanyID:   companyID,
		Name:        fmt.Sprintf("Zz Promo %d", time.Now().UnixNano()),
		ProductType: ProductTypeMedicine,
		Price:       9,
		Strength:    "100mg",
	}, 1)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if status := productStatus(t, c, created.ID); status != PromotionDraft {
		t.Fatalf("new admin product must be draft, got %q", status)
	}

	targets, err := c.RequestPromotionApproval(ctx, companyID, nil, 1)
	if err != nil {
		t.Fatalf("request all: %v", err)
	}
	if len(targets) != 1 || targets[0].ID != created.ID {
		t.Fatalf("request all should target the draft: %+v", targets)
	}
	if status := productStatus(t, c, created.ID); status != PromotionSubmitted {
		t.Fatalf("request must submit, got %q", status)
	}
	var submittedAt, requestedAt *time.Time
	if err := c.Pool().QueryRow(ctx,
		`SELECT submitted_at, promotion_requested_at FROM medicines WHERE id = $1`,
		created.ID).Scan(&submittedAt, &requestedAt); err != nil {
		t.Fatalf("read timestamps: %v", err)
	}
	if submittedAt == nil || requestedAt == nil {
		t.Fatal("submitted_at and promotion_requested_at must be stamped")
	}
	assertAudit(t, c, "promotion.request", created.ID)

	// Another organisation's id cannot be swept into the request.
	otherProduct, err := c.CreateProduct(ctx, NewProduct{
		CompanyID: otherID, Name: fmt.Sprintf("Zz Other %d", time.Now().UnixNano()),
		ProductType: ProductTypeMedicine,
	}, 1)
	if err != nil {
		t.Fatalf("create other draft: %v", err)
	}
	none, err := c.RequestPromotionApproval(ctx, companyID, []string{otherProduct.ID}, 1)
	if err != nil {
		t.Fatalf("scoped request: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("cross-company request must be empty: %+v", none)
	}
	if status := productStatus(t, c, otherProduct.ID); status != PromotionDraft {
		t.Fatalf("other product must stay draft, got %q", status)
	}

	if err := c.ApprovePromotion(ctx, companyID, created.ID, 2); err != nil {
		t.Fatalf("approve: %v", err)
	}
	assertAudit(t, c, "promotion.approved", created.ID)

	if err := c.FlagForReview(ctx, companyID, created.ID, 1); err != nil {
		t.Fatalf("flag for review: %v", err)
	}
	assertAudit(t, c, "promotion.flag_for_review", created.ID)
	if err := c.FlagForReview(ctx, companyID, created.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("flagging a non-approved row must be a no-op, got %v", err)
	}

	if err := c.DeclinePromotion(ctx, companyID, created.ID, "price is missing", 2); err != nil {
		t.Fatalf("decline: %v", err)
	}
	assertAudit(t, c, "promotion.rejected", created.ID)
	var reason string
	if err := c.Pool().QueryRow(ctx,
		`SELECT rejection_reason FROM medicines WHERE id = $1`, created.ID).Scan(&reason); err != nil {
		t.Fatalf("read reason: %v", err)
	}
	if reason != "price is missing" {
		t.Fatalf("rejection reason = %q", reason)
	}

	// A rejected row is eligible for a new request, which clears the reason.
	targets, err = c.RequestPromotionApproval(ctx, companyID, []string{created.ID}, 1)
	if err != nil || len(targets) != 1 {
		t.Fatalf("re-request rejected product: %v %+v", err, targets)
	}
	if err := c.Pool().QueryRow(ctx,
		`SELECT COALESCE(rejection_reason, '') FROM medicines WHERE id = $1`, created.ID).Scan(&reason); err != nil {
		t.Fatalf("read cleared reason: %v", err)
	}
	if reason != "" {
		t.Fatalf("request must clear the old reason, got %q", reason)
	}
	n, err := c.SubmissionCount(ctx, companyID, PromotionSubmitted)
	if err != nil || n != 1 {
		t.Fatalf("submission count = %d, %v", n, err)
	}
}

func assertAudit(t *testing.T, c *SupabaseClient, action, targetID string) {
	t.Helper()
	var n int
	if err := c.Pool().QueryRow(context.Background(),
		`SELECT count(*) FROM audit_log WHERE action = $1 AND target_id = $2`,
		action, targetID).Scan(&n); err != nil {
		t.Fatalf("audit query: %v", err)
	}
	if n == 0 {
		t.Fatalf("missing audit row %q for %s", action, targetID)
	}
}
