package services

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestOrgReportCountsActivityAndCatalogue(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	companyID := createLiveCompany(t, c, "zz-org-report")
	suffix := time.Now().UnixNano()

	for _, eventType := range []string{EventQuoteRequested, EventReplyReceived, EventConsentWithdrawn} {
		if _, err := c.RecordCustomerEvent(ctx, CustomerEvent{
			CompanyID: companyID, Phone: "+251900000000", EventType: eventType,
		}); err != nil {
			t.Fatalf("event %s: %v", eventType, err)
		}
	}

	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO buyers (company_id, phone_number, opt_in, telegram_chat_id, telegram_opt_in)
		VALUES ($1, '+251911000001', true, 123456789, true)
	`, companyID); err != nil {
		t.Fatalf("buyer: %v", err)
	}

	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO medicines (company_id, name, category, price, stock_qty, expiry_date, product_type, promotion_status)
		VALUES ($1, 'Test product', 'Analgesics', 10, 5, CURRENT_DATE + 10, 'medicine', 'draft')
	`, companyID); err != nil {
		t.Fatalf("product: %v", err)
	}

	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO media (company_id, owner_type, owner_id, kind, file_name, object_key, mime_type, uploaded_by)
		VALUES ($1, 'company', $1, 'license', 'licence.pdf', $2, 'application/pdf', 0)
	`, companyID, fmt.Sprintf("test/licence-%d.pdf", suffix)); err != nil {
		t.Fatalf("licence media: %v", err)
	}

	var channelID string
	if err := c.Pool().QueryRow(ctx, `
		INSERT INTO telegram_channels (company_id, chat_id, title)
		VALUES ($1, $2, 'Test channel') RETURNING id
	`, companyID, -1000000000000-(suffix%1000000000)).Scan(&channelID); err != nil {
		t.Fatalf("channel: %v", err)
	}
	if _, err := c.Pool().Exec(ctx, `
		INSERT INTO channel_posts (channel_id, company_id, body, posted_at)
		VALUES ($1, $2, 'hello', now())
	`, channelID, companyID); err != nil {
		t.Fatalf("channel post: %v", err)
	}

	report, err := c.OrgReportFor(ctx, companyID)
	if err != nil {
		t.Fatalf("org report: %v", err)
	}
	if report.Leads != 1 || report.Replies != 1 || report.ConsentWithdrawn != 1 {
		t.Fatalf("engagement leads=%d replies=%d consent_withdrawn=%d",
			report.Leads, report.Replies, report.ConsentWithdrawn)
	}
	if report.LicenceDocuments != 1 || report.ChannelPosts != 1 {
		t.Fatalf("activity licences=%d posts=%d", report.LicenceDocuments, report.ChannelPosts)
	}
	if report.ContactsTotal != 1 || report.ContactsOptedIn != 1 ||
		report.TelegramReachable != 1 || report.TelegramOptedIn != 1 {
		t.Fatalf("contacts total=%d opted_in=%d reachable=%d telegram_opted_in=%d",
			report.ContactsTotal, report.ContactsOptedIn,
			report.TelegramReachable, report.TelegramOptedIn)
	}
	if report.ProductsTotal != 1 || report.Medicines != 1 || report.Draft != 1 ||
		report.WithPrice != 1 || report.InStock != 1 || report.MissingImage != 1 ||
		report.Expiring30 != 1 {
		t.Fatalf("products total=%d medicines=%d draft=%d with_price=%d in_stock=%d missing_image=%d expiring_30=%d",
			report.ProductsTotal, report.Medicines, report.Draft, report.WithPrice,
			report.InStock, report.MissingImage, report.Expiring30)
	}
	if len(report.TopCategories) != 1 || report.TopCategories[0].Name != "Analgesics" ||
		report.TopCategories[0].Count != 1 {
		t.Fatalf("top categories = %+v", report.TopCategories)
	}

	products, err := c.ReportProducts(ctx, companyID)
	if err != nil {
		t.Fatalf("report products: %v", err)
	}
	if len(products) != 1 || products[0].Name != "Test product" || products[0].HasImage {
		t.Fatalf("report products = %+v", products)
	}
}
