package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/importer"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// The staged import flow.
//
// A catalogue upload is a bulk write over hundreds of rows, and the usual failure
// is a file that is right for 200 entries and wrong for 200 more. The rows are
// therefore staged and shown before anything is written, and the values an update
// would overwrite are captured so the import can be undone.

// registerImportRoutes wires the import commands.
func (h *AdminHandler) registerImportRoutes(g tb.MiddlewareFunc) {
	h.bot.Handle("/import", g(h.handleImportHelp))
	h.bot.Handle("/import/apply", g(h.handleImportApply))
	h.bot.Handle("/import/discard", g(h.handleImportDiscard))
	h.bot.Handle("/import/rollback", g(h.handleImportRollback))
}

func (h *AdminHandler) handleImportHelp(c tb.Context) error {
	// This used to print all the product columns as a wall of backticked
	// names for the operator to transcribe by hand. The templates carry the
	// same information in a form that can be filled in and sent straight back,
	// so the help now offers those and keeps the full reference one tap away.
	return Screen{
		Text: "📥 *Import*\n\n" +
			"Download a template, fill it in, and send the file back here. " +
			"Everything is shown to you before a single row is written.\n\n" +
			"You can also attach a file straight away.\n\n" +
			"*A product needs a generic name, an equipment name or a brand. Contacts need `phone_number`.*\n\n" +
			"Consent is never changed by a file: a contact who opted out stays opted out.",
		Markup: importHelpMarkup(),
	}.Send(c)
}

func importHelpMarkup() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "📄 Products CSV", Data: "tpl:products:csv"},
		tb.Btn{Text: "📊 Products Excel", Data: "tpl:products:xlsx"},
	)
	inlineRow(m,
		tb.Btn{Text: "📄 Contacts CSV", Data: "tpl:contacts:csv"},
		tb.Btn{Text: "📊 Contacts Excel", Data: "tpl:contacts:xlsx"},
	)
	inlineRow(m,
		tb.Btn{Text: "📋 Column reference", Data: "tplhelp:products"},
		tb.Btn{Text: "🏢 Organisations", Data: dashOrgs},
	)
	inlineRow(m, backRow()...)
	return m
}

// handleImportUpload stages an attached catalogue or contact file.
func (h *AdminHandler) handleImportUpload(c tb.Context) error {
	ctx := context.Background()

	doc := c.Message().Document
	if doc == nil {
		return nil
	}
	name := SafeTelegramName(doc.FileName)

	isWorkbook := services.IsSpreadsheet(name)
	isCSV := strings.HasSuffix(strings.ToLower(name), ".csv")
	if !isWorkbook && !isCSV {
		return nil
	}

	company, ok := h.orgFor(ctx, c)
	if !ok {
		return nil
	}

	data, err := downloadTelegramFile(h.bot, doc.FileID, services.MaxMediaBytes)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	// A workbook is converted to CSV first so one parser, and therefore one set
	// of validation rules, covers both formats.
	payload := string(data)
	if isWorkbook {
		converted, err := services.ReadSpreadsheet(data)
		if err != nil {
			return c.Send("❌ " + err.Error())
		}
		payload = converted
	}

	return h.stageAttachment(c, ctx, company, name, payload)
}

func (h *AdminHandler) stageAttachment(c tb.Context, ctx context.Context, company *services.Company, fileName, payload string) error {
	// The format is detected from the header rather than chosen by the operator:
	// sending a contact list to the product importer is the mix-up worth
	// preventing, and a file that is clearly one or the other needs no decision.
	switch {
	case importer.LooksLikeMedicines(importer.HeaderOf(payload)):
		return h.stageProducts(c, ctx, company, fileName, payload)
	case importer.LooksLikeBuyers(importer.HeaderOf(payload)):
		return h.stageContacts(c, ctx, company, fileName, payload)
	default:
		return c.Send("❌ I could not tell whether this is a product catalogue or a contact list.\n\n" +
			"A catalogue needs a name, generic name or equipment name column, " +
			"plus at least one product column such as price, stock, category or notes. " +
			"A contact list needs `phone_number`.")
	}
}

func (h *AdminHandler) stageProducts(c tb.Context, ctx context.Context, company *services.Company, fileName, payload string) error {
	parsed, err := importer.Medicines(payload)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	if len(parsed.Rows) == 0 {
		return c.Send("No usable product rows were found in that file.")
	}

	batch, err := h.supabase.StageProductImports(ctx, company.ID, fileName, parsed.Rows, c.Sender().ID)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(company.ID))

	return h.sendImportPreview(c, ctx, company, batch, parsed.Rejected, nil)
}

func (h *AdminHandler) stageContacts(c tb.Context, ctx context.Context, company *services.Company, fileName, payload string) error {
	parsed, err := importer.Buyers(payload)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	if len(parsed.Rows) == 0 {
		return c.Send("No usable contact rows were found in that file.")
	}

	batch, err := h.supabase.StageContactImports(ctx, company.ID, fileName, parsed.Rows, c.Sender().ID)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	_ = h.fsm.SetActiveOrg(ctx, c.Sender().ID, services.ShortID(company.ID))

	return h.sendImportPreview(c, ctx, company, batch, parsed.Rejected, nil)
}

// sendImportPreview shows what the import would do.
func (h *AdminHandler) sendImportPreview(c tb.Context, ctx context.Context, company *services.Company, batch *services.ImportBatch, rejected, warnings []importer.RowError) error {
	kind := "products"
	if batch.Kind == services.ImportContacts {
		kind = "contacts"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📥 *Staged import* — %s\n\nOrganisation: *%s*\nFile: `%s`\n\n", kind, company.Name, batch.FileName)
	fmt.Fprintf(&sb, "🆕 New: *%d*\n", batch.Added)
	fmt.Fprintf(&sb, "✏️ Update: *%d*\n", batch.Updated)
	fmt.Fprintf(&sb, "⚪ Unchanged: *%d*\n", batch.Unchanged)
	if batch.Errors > 0 {
		fmt.Fprintf(&sb, "⚠️ Unusable: *%d*\n", batch.Errors)
	}
	if batch.Kind == services.ImportProducts {
		sb.WriteString("\nOnly columns present in the file are changed; omitted columns keep their current values.\n")
	}
	if len(rejected) > 0 {
		fmt.Fprintf(&sb, "🚫 Skipped rows: *%d*\n", len(rejected))
	}

	// A sample of what would change, so the operator can judge the file without
	// committing it.
	if sample, err := h.supabase.ImportRows(ctx, batch.ID, services.ImportUpdated, 5, 0); err == nil && len(sample) > 0 {
		sb.WriteString("\n*Sample of changes:*\n")
		for _, row := range sample {
			fmt.Fprintf(&sb, "  • `%s` %s → %s\n", row.Key,
				truncateValue(row.Previous["price"], row.Previous["name"]),
				truncateValue(row.Payload["price"], row.Payload["name"]))
		}
	}
	if errs, err := h.supabase.ImportRows(ctx, batch.ID, services.ImportError, 5, 0); err == nil && len(errs) > 0 {
		sb.WriteString("\n*Unusable rows:*\n")
		for _, row := range errs {
			fmt.Fprintf(&sb, "  • line %d: %s\n", row.RowNumber, row.Error)
		}
	}

	if len(rejected) > 0 {
		sb.WriteString("\n*Skipped rows:*\n")
		for i, r := range rejected {
			if i >= 4 {
				fmt.Fprintf(&sb, "  …and %d more\n", len(rejected)-4)
				break
			}
			fmt.Fprintf(&sb, "  • line %d: %s\n", r.Row, r.Msg)
		}
	}
	if len(warnings) > 0 {
		sb.WriteString("\n*Warnings — these fields were left unset:*\n")
		for i, w := range warnings {
			if i >= 4 {
				fmt.Fprintf(&sb, "  …and %d more\n", len(warnings)-4)
				break
			}
			if w.Field != "" {
				fmt.Fprintf(&sb, "  • block %d: %s: %s\n", w.Row, w.Field, w.Msg)
			} else {
				fmt.Fprintf(&sb, "  • block %d: %s\n", w.Row, w.Msg)
			}
		}
	}

	// The full id, not the short one. CommitImport looks the batch up with
	// "WHERE id = $1" against a uuid column, and import_batches has no short_id
	// column, so a 12-character short id matched nothing and Apply could never
	// succeed. The payload is 4 + 36 + 6 bytes, well inside Telegram's 64.
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✅ Apply", Data: "imp:" + batch.ID + ":apply"},
		tb.Btn{Text: "🗑 Discard", Data: "imp:" + batch.ID + ":discard"},
	)

	notice := ""
	if batch.Kind == services.ImportContacts {
		notice = "\n\nℹ️ Consent is not changed by this file. A contact who opted out stays opted out."
	}

	return c.Send(sb.String()+notice, markup, tb.ModeMarkdown)
}

func (h *AdminHandler) handleImportApply(c tb.Context) error {
	ctx := context.Background()

	batchID, err := h.batchFromArgs(c)
	if err != nil {
		return c.Send("Usage: `/import/apply <batch>`")
	}

	result, err := h.supabase.CommitImport(ctx, batchID, c.Sender().ID)
	if err != nil {
		if errors.Is(err, services.ErrImportNotStaged) {
			return c.Send("That import has already been applied or discarded.")
		}
		return c.Send("❌ " + err.Error())
	}

	return c.Send(fmt.Sprintf(
		"✅ *Import applied*\n\n🆕 Added: *%d*\n✏️ Updated: *%d*\n⚪ Unchanged: *%d*\n\n"+
			"Batch `%s` can be undone with `/import/rollback %s`.",
		result.Added, result.Updated, result.Unchanged,
		batchID, batchID))
}

func (h *AdminHandler) handleImportDiscard(c tb.Context) error {
	ctx := context.Background()

	batchID, err := h.batchFromArgs(c)
	if err != nil {
		return c.Send("Usage: `/import/discard <batch>`")
	}

	if err := h.supabase.DiscardBatch(ctx, batchID); err != nil {
		if errors.Is(err, services.ErrImportNotStaged) {
			return c.Send("That import has already been applied or discarded.")
		}
		return c.Send("❌ " + err.Error())
	}
	return c.Send("🗑 Import discarded. Nothing was written.")
}

func (h *AdminHandler) handleImportRollback(c tb.Context) error {
	ctx := context.Background()

	batchID, err := h.batchFromArgs(c)
	if err != nil {
		return c.Send("Usage: `/import/rollback <batch>`")
	}

	result, err := h.supabase.RollbackImport(ctx, batchID, c.Sender().ID)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	msg := fmt.Sprintf("↩️ *Import rolled back*\n\n➖ Removed: *%d*\n↩️ Restored: *%d*", result.Added, result.Updated)
	if result.Skipped > 0 {
		// Being explicit matters: a partial rollback that quietly skipped rows
		// would leave the operator believing the catalogue is back to normal.
		msg += fmt.Sprintf("\n\n⚠️ *%d* row(s) could not be restored and were left as they are. "+
			"Check them before the next import.", result.Skipped)
	}
	return c.Send(msg)
}

// batchFromArgs resolves a batch short id.
func (h *AdminHandler) batchFromArgs(c tb.Context) (string, error) {
	a := args(c)
	if len(a) == 0 {
		return "", errors.New("no batch id")
	}
	// The batch id is a uuid. Commands show the full value because a short id
	// is not a lookup key, and handing the operator an id the next command
	// cannot use is worse than showing a long one.
	return strings.TrimSpace(a[0]), nil
}

// truncateValue renders a field for a preview line.
func truncateValue(v any, name any) string {
	nameText := services.SafeFileName(fmt.Sprint(name))
	if nameText == "" {
		nameText = "—"
	}
	price := fmt.Sprint(v)
	if price == "" || price == "<nil>" {
		return nameText
	}
	if len(price) > 20 {
		price = price[:20]
	}
	return nameText
}

// handleImportCallback dispatches the staged-import buttons.
func (h *AdminHandler) handleImportCallback(c tb.Context, data string) error {
	parts := strings.Split(data, ":")
	if len(parts) != 3 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	batchID, action := parts[1], parts[2]

	ctx := context.Background()

	switch action {
	case "apply":
		if err := c.Respond(&tb.CallbackResponse{Text: "Applying…"}); err != nil {
			return err
		}
		result, err := h.supabase.CommitImport(ctx, batchID, c.Sender().ID)
		if err != nil {
			if errors.Is(err, services.ErrImportNotStaged) {
				return c.Send("That import has already been applied or discarded.")
			}
			return c.Send("❌ " + err.Error())
		}
		return c.Send(fmt.Sprintf(
			"✅ *Import applied*\n\n🆕 Added: *%d*\n✏️ Updated: *%d*\n⚪ Unchanged: *%d*\n\n"+
				"Batch `%s` can be undone with `/import/rollback %s`.",
			result.Added, result.Updated, result.Unchanged,
			batchID, batchID))

	case "discard":
		// Two-step: applying is deliberate, but so is throwing away a staged
		// import the operator may have only just been shown.
		if err := c.Respond(&tb.CallbackResponse{Text: "Confirm discard", ShowAlert: true}); err != nil {
			return err
		}
		return c.Send(fmt.Sprintf("🗑 Discard this staged import?\n\nSend `/import/discard %s` to confirm.",
			batchID))

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

// orgFor resolves the organisation the operator is working on.
func (h *AdminHandler) orgFor(ctx context.Context, c tb.Context) (*services.Company, bool) {
	return orgContext(ctx, c, h.supabase, h.fsm, h.orgPicker(c))
}
