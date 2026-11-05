package migrations

import (
	"io/fs"
	"testing"
)

// The bot's tables (companies, buyers, medicines, staff, audit_log) are
// created only here -- the httpSMS API's GORM automigrate does not own them --
// so a migration set missing 001 leaves a fresh database unable to start.
func TestEmbeddedSetIsCompleteAndOrdered(t *testing.T) {
	want := []string{
		"001_core.sql",
		"002_admin_orgs.sql",
		"003_delivery_ledger.sql",
		"004_staff_source.sql",
		"005_media.sql",
		"006_catalogue_fields.sql",
		"007_scale_indexes.sql",
		"008_short_ids.sql",
		"009_multi_unbound_orgs.sql",
		"010_media_foreign_keys.sql",
		"011_telegram_update_dedupe.sql",
		"012_inbound_and_channels.sql",
		"013_import_batches.sql",
		"014_buyers_profile_fields.sql",
		"015_campaign_claim_time.sql",
		"016_org_and_product_fields.sql",
		"017_telegram_bridge.sql",
		"018_importer_workflow.sql",
		"019_campaign_message_unknown.sql",
		"020_distributor_org_type.sql",
		"021_buyer_timestamps.sql",
		"022_product_type_general.sql",
		"023_equipment_name_trgm.sql",
		"024_telegram_chat_registry.sql",
		"025_product_raw_text.sql",
		"026_workspaces.sql",
	}

	entries, err := fs.Glob(files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Fatalf("expected %d migrations, found %d: %v", len(want), len(entries), entries)
	}
	for i, name := range want {
		if entries[i] != name {
			t.Fatalf("migration %d is %q, want %q", i, entries[i], name)
		}
	}
}

// Every migration must be re-runnable: migrations.Run applies each file inside a
// transaction but tracks it only by filename, and a partially applied file is
// retried on the next boot.
func TestEveryMigrationIsEmbeddedNonEmpty(t *testing.T) {
	entries, err := fs.Glob(files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range entries {
		body, err := files.ReadFile(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(body) == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
}
