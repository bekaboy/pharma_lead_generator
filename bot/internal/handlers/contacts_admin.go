package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

const (
	contactsCheckMissingKey = "contacts_missing"
	contactsCheckPresentKey = "contacts_present"
	contactsMaxCheck        = 5000
	contactsFileCapacity    = 250
	contactsZipLimit        = 45 << 20
)

var contactPhonePattern = regexp.MustCompile(`\+?\d[\d\s().-]{6,}\d`)

func (h *AdminHandler) renderContactsMenu(c tb.Context, ctx context.Context) error {
	client, err := h.csvForWorkspace(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("👥 *Customer contacts*\n\nContacts service is not configured.")
	}
	summary, err := client.Summary(ctx)
	if err != nil {
		return c.Send("❌ Could not load customer contacts: " + contactsErrorText(err))
	}

	text := fmt.Sprintf("👥 *Customer contacts*\n\n%d CSV files · %d contacts · %d invalid",
		summary.Total, summary.TotalContacts, summary.TotalInvalid)
	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "📦 List all contacts", Data: "cc:list"},
		tb.Btn{Text: "📄 CSV files summary", Data: "cc:s:0"},
	)
	inlineRow(m,
		tb.Btn{Text: "✅ Check contacts", Data: "cc:k"},
		tb.Btn{Text: "🏠 Dashboard", Data: dashHome},
	)
	return c.Send(text, m, tb.ModeMarkdown)
}

func (h *AdminHandler) handleContactsCallback(c tb.Context, data string) error {
	ctx := context.Background()
	if _, err := h.csvForWorkspace(ctx, h.workspaceID(c)); err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Contacts service is not configured", ShowAlert: true})
	}
	respond := func() error { return c.Respond(&tb.CallbackResponse{}) }

	switch {
	case data == "cc:menu":
		if err := respond(); err != nil {
			return err
		}
		_ = h.fsm.ClearState(ctx, c.Sender().ID)
		return h.renderContactsMenu(c, ctx)
	case data == "cc:list":
		if err := respond(); err != nil {
			return err
		}
		return h.sendContactsZIP(c, ctx)
	case data == "cc:k":
		if err := respond(); err != nil {
			return err
		}
		if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateContactsCheck, map[string]string{}, 0); err != nil {
			return c.Send("❌ Could not start the contact check: " + err.Error())
		}
		m := &tb.ReplyMarkup{}
		inlineRow(m, tb.Btn{Text: "❌ Cancel", Data: "cc:cancel"})
		return c.Send("✅ *Check contacts*\n\nPaste phone numbers, or send a CSV/XLSX file.\n"+
			"You can separate numbers with new lines, commas, semicolons or tabs.", m, tb.ModeMarkdown)
	case data == "cc:append":
		if err := respond(); err != nil {
			return err
		}
		return h.appendMissingContacts(c, ctx)
	case data == "cc:cancel":
		if err := respond(); err != nil {
			return err
		}
		_ = h.fsm.ClearState(ctx, c.Sender().ID)
		return h.renderContactsMenu(c, ctx)
	case strings.HasPrefix(data, "cc:s:"):
		offset := services.ParseIntDefault(strings.TrimPrefix(data, "cc:s:"), 0)
		if err := respond(); err != nil {
			return err
		}
		return h.renderContactsSummary(c, ctx, offset)
	case strings.HasPrefix(data, "cc:f:"):
		parts := strings.Split(strings.TrimPrefix(data, "cc:f:"), ":")
		if len(parts) != 2 {
			return c.Respond(&tb.CallbackResponse{Text: "Invalid contact file", ShowAlert: true})
		}
		offset := services.ParseIntDefault(parts[1], 0)
		if err := respond(); err != nil {
			return err
		}
		return h.renderContactsFile(c, ctx, parts[0], offset)
	case strings.HasPrefix(data, "cc:x:"):
		fileID := strings.TrimPrefix(data, "cc:x:")
		if err := respond(); err != nil {
			return err
		}
		return h.sendContactsExport(c, ctx, fileID)
	}
	return c.Respond(&tb.CallbackResponse{Text: "Unknown contact action", ShowAlert: true})
}

func (h *AdminHandler) renderContactsSummary(c tb.Context, ctx context.Context, offset int) error {
	client, err := h.csvForWorkspace(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ Could not load CSV files: " + contactsErrorText(err))
	}
	summary, err := client.Summary(ctx)
	if err != nil {
		return c.Send("❌ Could not load CSV files: " + contactsErrorText(err))
	}
	if summary.Total == 0 {
		return c.Send("There are no CSV files yet.", dashboardButton())
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(summary.Files) {
		offset = ((len(summary.Files) - 1) / 8) * 8
	}
	end := offset + 8
	if end > len(summary.Files) {
		end = len(summary.Files)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "📄 *CSV files* — %d–%d of %d\n\n", offset+1, end, len(summary.Files))
	m := &tb.ReplyMarkup{}
	for _, file := range summary.Files[offset:end] {
		label := fmt.Sprintf("📄 %s — %d contacts · %d invalid", file.Name, file.RowCount, file.InvalidCount)
		inlineRow(m, tb.Btn{Text: truncateRunes(label, 60), Data: fmt.Sprintf("cc:f:%s:%d", file.ID, offset)})
	}
	var nav []tb.Btn
	if offset > 0 {
		nav = append(nav, tb.Btn{Text: "⬅ Previous", Data: fmt.Sprintf("cc:s:%d", maxInt(0, offset-8))})
	}
	if end < len(summary.Files) {
		nav = append(nav, tb.Btn{Text: "Next ➡", Data: fmt.Sprintf("cc:s:%d", end)})
	}
	if len(nav) > 0 {
		inlineRow(m, nav...)
	}
	inlineRow(m, tb.Btn{Text: "⬅ Customer contacts", Data: "cc:menu"}, tb.Btn{Text: "🏠 Dashboard", Data: dashHome})
	return c.Send(b.String(), m, tb.ModeMarkdown)
}

func (h *AdminHandler) renderContactsFile(c tb.Context, ctx context.Context, fileID string, offset int) error {
	client, err := h.csvForWorkspace(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ Could not load CSV files: " + contactsErrorText(err))
	}
	summary, err := client.Summary(ctx)
	if err != nil {
		return c.Send("❌ Could not load CSV files: " + contactsErrorText(err))
	}
	var file *services.BulkCSVFileSummary
	for index := range summary.Files {
		if summary.Files[index].ID == fileID {
			file = &summary.Files[index]
			break
		}
	}
	if file == nil {
		return c.Send("That CSV file no longer exists.")
	}

	lastSent := "never"
	if file.LastSentAt != nil {
		lastSent = file.LastSentAt.UTC().Format("02 Jan 2006 15:04")
	}
	preview := file.ContentPreview
	if strings.TrimSpace(preview) == "" {
		preview = "(none)"
	}
	text := fmt.Sprintf("📄 %s\n\nStatus: %s\nContacts: %d · valid: %d · invalid: %d\n"+
		"Duplicates: %d · cross-file duplicates: %d\nOverrides: %d\n"+
		"Contact column: %s · content column: %s\nSender: %s\n"+
		"Content preview: %s\nLast sent: %s\nUpdated: %s",
		file.Name, file.Status, file.RowCount, file.ValidCount, file.InvalidCount,
		file.DuplicateCount, file.CrossFileDuplicateCount, file.ContentOverrideCount,
		displayOr(file.ContactColumn, "(not detected)"), displayOr(file.ContentColumn, "(not detected)"),
		displayOr(file.DefaultSender, "(not set)"), preview, lastSent,
		file.UpdatedAt.UTC().Format("02 Jan 2006 15:04"))

	m := &tb.ReplyMarkup{}
	inlineRow(m,
		tb.Btn{Text: "📄 Download CSV", Data: "cc:x:" + file.ID},
		tb.Btn{Text: "⬅ Files", Data: fmt.Sprintf("cc:s:%d", offset)},
	)
	inlineRow(m, tb.Btn{Text: "⬅ Customer contacts", Data: "cc:menu"})
	return c.Send(text, m)
}

func (h *AdminHandler) sendContactsExport(c tb.Context, ctx context.Context, fileID string) error {
	client, err := h.csvForWorkspace(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ Could not download that CSV file: " + contactsErrorText(err))
	}
	data, filename, err := client.Export(ctx, fileID)
	if err != nil {
		return c.Send("❌ Could not download that CSV file: " + contactsErrorText(err))
	}
	filename = exportContactFilename(filename, fileID)
	doc := &tb.Document{
		File:     tb.FromReader(bytes.NewReader(data)),
		FileName: filename,
		MIME:     "text/csv",
		Caption:  "Customer contacts export",
	}
	return c.Send(doc)
}

func (h *AdminHandler) sendContactsZIP(c tb.Context, ctx context.Context) error {
	client, err := h.csvForWorkspace(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ Could not load customer contacts: " + contactsErrorText(err))
	}
	summary, err := client.Summary(ctx)
	if err != nil {
		return c.Send("❌ Could not load customer contacts: " + contactsErrorText(err))
	}
	if summary.Total == 0 {
		return c.Send("There are no CSV files yet.", dashboardButton())
	}
	data, err := h.buildContactsZIP(ctx, h.workspaceID(c), summary)
	if err != nil {
		if errors.Is(err, errContactsZipTooLarge) {
			return c.Send("The combined contacts archive is too large to send. Open CSV files summary and download files individually.", dashboardButton())
		}
		return c.Send("❌ Could not build the contacts archive: " + contactsErrorText(err))
	}
	name := "contacts-" + time.Now().UTC().Format("2006-01-02") + ".zip"
	doc := &tb.Document{
		File:     tb.FromReader(bytes.NewReader(data)),
		FileName: name,
		MIME:     "application/zip",
		Caption: fmt.Sprintf("%d CSV files · %d contacts · %d invalid · generated %s",
			summary.Total, summary.TotalContacts, summary.TotalInvalid, time.Now().UTC().Format("02 Jan 2006")),
	}
	return c.Send(doc)
}

func (h *AdminHandler) awaitingContactsCheck(ctx context.Context, userID int64) bool {
	state, err := h.fsm.GetCurrentState(ctx, userID)
	return err == nil && state == fsm.StateContactsCheck
}

func (h *AdminHandler) HandleContactsCheckText(c tb.Context, text string) error {
	if _, err := h.csvForWorkspace(context.Background(), h.workspaceID(c)); err != nil {
		return c.Send("Contacts service is not configured.")
	}
	numbers := parseContactText(text)
	if len(numbers) == 0 {
		return c.Send("Send at least one phone number, or a CSV/XLSX file.")
	}
	if len(numbers) > contactsMaxCheck {
		return c.Send(fmt.Sprintf("That is %d numbers. Check at most %d at a time.", len(numbers), contactsMaxCheck))
	}
	return h.runContactsCheck(c, numbers)
}

func (h *AdminHandler) HandleContactsCheckDocument(c tb.Context) error {
	if _, err := h.csvForWorkspace(context.Background(), h.workspaceID(c)); err != nil {
		return c.Send("Contacts service is not configured.")
	}
	doc := c.Message().Document
	if doc == nil {
		return c.Send("Send a CSV or XLSX file.")
	}
	name := SafeTelegramName(doc.FileName)
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".csv" && ext != ".xlsx" {
		return c.Send("Send a .csv or .xlsx file for the contact check.")
	}
	data, err := downloadTelegramFile(h.bot, doc.FileID, services.MaxMediaBytes)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	if ext == ".xlsx" {
		converted, err := services.ReadSpreadsheet(data)
		if err != nil {
			return c.Send("❌ " + err.Error())
		}
		data = []byte(converted)
	}
	numbers, err := contactNumbersFromCSV(data)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	if len(numbers) == 0 {
		return c.Send("No phone numbers were found in that file.")
	}
	if len(numbers) > contactsMaxCheck {
		return c.Send(fmt.Sprintf("That file has %d numbers. Check at most %d at a time.", len(numbers), contactsMaxCheck))
	}
	return h.runContactsCheck(c, numbers)
}

func (h *AdminHandler) runContactsCheck(c tb.Context, numbers []string) error {
	ctx := context.Background()
	client, err := h.csvForWorkspace(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ Could not check contacts: " + contactsErrorText(err))
	}
	check, err := client.CheckContacts(ctx, numbers)
	if err != nil {
		return c.Send("❌ Could not check contacts: " + contactsErrorText(err))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "✅ Contact check\n\nInput: %d · Valid: %d · Present: %d · Missing: %d · Invalid: %d",
		check.InputCount, check.ValidCount, len(check.Present), len(check.Missing), check.InvalidCount)
	if check.DuplicateInputCount > 0 {
		fmt.Fprintf(&b, "\nDuplicate inputs: %d", check.DuplicateInputCount)
	}
	if len(check.Present) > 0 {
		b.WriteString("\n\nPresent:")
		limit := minInt(10, len(check.Present))
		for _, item := range check.Present[:limit] {
			location := "unknown file"
			if len(item.Files) > 0 {
				location = fmt.Sprintf("%s (row %d)", item.Files[0].Name, item.Files[0].Position)
				if len(item.Files) > 1 {
					location += fmt.Sprintf(" +%d more", len(item.Files)-1)
				}
			}
			fmt.Fprintf(&b, "\n• %s — %s", item.PhoneNumber, location)
		}
		if len(check.Present) > limit {
			fmt.Fprintf(&b, "\n…and %d more", len(check.Present)-limit)
		}
	}
	if len(check.Missing) > 0 {
		b.WriteString("\n\nMissing:")
		limit := minInt(10, len(check.Missing))
		for _, number := range check.Missing[:limit] {
			fmt.Fprintf(&b, "\n• %s", number)
		}
		if len(check.Missing) > limit {
			fmt.Fprintf(&b, "\n…and %d more", len(check.Missing)-limit)
		}
	}
	if len(check.Invalid) > 0 {
		b.WriteString("\n\nInvalid:")
		limit := minInt(5, len(check.Invalid))
		for _, item := range check.Invalid[:limit] {
			fmt.Fprintf(&b, "\n• %q — %s", item.Value, item.Reason)
		}
		if len(check.Invalid) > limit {
			fmt.Fprintf(&b, "\n…and %d more", len(check.Invalid)-limit)
		}
	}

	missingJSON, _ := json.Marshal(check.Missing)
	data := map[string]string{
		contactsCheckMissingKey: string(missingJSON),
		contactsCheckPresentKey: strconv.Itoa(len(check.Present)),
	}
	if err := h.fsm.SetState(ctx, c.Sender().ID, fsm.StateContactsCheck, data, 0); err != nil {
		return c.Send("❌ Could not save the check result: " + err.Error())
	}

	m := &tb.ReplyMarkup{}
	if len(check.Missing) > 0 {
		inlineRow(m, tb.Btn{Text: fmt.Sprintf("➕ Add %d missing", len(check.Missing)), Data: "cc:append"})
	}
	inlineRow(m,
		tb.Btn{Text: "⬅ Customer contacts", Data: "cc:menu"},
		tb.Btn{Text: "❌ Cancel", Data: "cc:cancel"},
	)
	return c.Send(b.String(), m)
}

func (h *AdminHandler) appendMissingContacts(c tb.Context, ctx context.Context) error {
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateContactsCheck {
		return c.Send("Check the contacts again before adding them.", menuButton())
	}
	var missing []string
	if raw := state.Data[contactsCheckMissingKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &missing); err != nil {
			return c.Send("The saved contact list is unreadable. Check the contacts again.", menuButton())
		}
	}
	if len(missing) == 0 {
		return c.Send("There are no missing contacts to add. Check the contacts again.", menuButton())
	}
	present, _ := strconv.Atoi(state.Data[contactsCheckPresentKey])

	files, err := h.allCSVFiles(ctx, h.workspaceID(c))
	if err != nil {
		return c.Send("❌ Could not load CSV files: " + contactsErrorText(err))
	}
	source := contactsSource(files)
	if source == nil {
		return c.Send("Create or update a CSV file with a sender and message first, then check these contacts again.", menuButton())
	}

	remaining := append([]string(nil), missing...)
	addedExisting := 0
	createdFiles := 0
	createdContacts := 0
	failures := make([]string, 0)
	reloaded := false
	aborted := false

	for len(remaining) > 0 {
		targets := contactsTargets(files)
		if len(targets) == 0 {
			break
		}
		progressed := false
		conflict := false
		aborted = false
		for targetIndex := range targets {
			target := &targets[targetIndex]
			if len(remaining) == 0 {
				break
			}
			capacity := contactsFileCapacity - target.RowCount
			if capacity <= 0 {
				continue
			}
			chunkSize := minInt(capacity, len(remaining))
			chunk := remaining[:chunkSize]
			result, addErr := h.bulkCSV.AddRows(ctx, target.ID, chunk, target.Revision, contactsFileCapacity)
			if addErr != nil {
				var apiErr *services.BulkCSVAPIError
				if errors.As(addErr, &apiErr) && apiErr.StatusCode == 409 && !reloaded {
					files, addErr = h.allCSVFiles(ctx, h.workspaceID(c))
					if addErr != nil {
						failures = append(failures, "reload: "+contactsErrorText(addErr))
						remaining = nil
						aborted = true
						break
					}
					reloaded = true
					conflict = true
					break
				}
				if !errors.As(addErr, &apiErr) || (apiErr.StatusCode != 400 && apiErr.StatusCode != 422) {
					failures = append(failures, fmt.Sprintf("%s: %s", target.Name, contactsErrorText(addErr)))
					aborted = true
					break
				}
				failures = append(failures, fmt.Sprintf("%s: %s", target.Name, contactsErrorText(addErr)))
				remaining = remaining[chunkSize:]
				continue
			}
			addedExisting += result.AddedCount
			if result.File != nil {
				for fileIndex := range files {
					if files[fileIndex].ID == target.ID {
						files[fileIndex].RowCount = result.File.RowCount
						files[fileIndex].Revision = result.File.Revision
						files[fileIndex].UpdatedAt = result.File.UpdatedAt
						break
					}
				}
			}
			remaining = remaining[chunkSize:]
			progressed = true
		}
		if len(remaining) == 0 || aborted {
			break
		}
		if conflict {
			continue
		}
		if !progressed {
			break
		}
	}
	if aborted {
		remaining = nil
	}

	overflow := 1
	for len(remaining) > 0 {
		chunkSize := minInt(contactsFileCapacity, len(remaining))
		chunk := remaining[:chunkSize]
		csvData, csvErr := contactsCSV(source.DefaultSender, source.DefaultContent, chunk)
		if csvErr != nil {
			failures = append(failures, "build file: "+csvErr.Error())
			remaining = remaining[chunkSize:]
			continue
		}
		now := time.Now().UTC()
		name := fmt.Sprintf("Contacts %s %d", now.Format("2006-01-02"), overflow)
		filename := fmt.Sprintf("contacts-%s-%d.csv", now.Format("20060102-150405"), overflow)
		imported, importErr := h.bulkCSV.Import(ctx, filename, name, source.DefaultSender, source.DefaultContent, csvData)
		if importErr != nil {
			failures = append(failures, fmt.Sprintf("%s: %s", name, contactsErrorText(importErr)))
			remaining = remaining[chunkSize:]
			overflow++
			continue
		}
		createdFiles++
		createdContacts += imported.RowCount
		remaining = remaining[chunkSize:]
		overflow++
	}

	added := addedExisting + createdContacts
	if added > 0 {
		_ = h.fsm.ClearState(ctx, c.Sender().ID)
	}

	var b strings.Builder
	b.WriteString("✅ Contact update\n\n")
	fmt.Fprintf(&b, "Added to existing files: %d\n", addedExisting)
	fmt.Fprintf(&b, "Created files: %d (%d contacts)\n", createdFiles, createdContacts)
	if present > 0 {
		fmt.Fprintf(&b, "Skipped present: %d\n", present)
	}
	if len(failures) > 0 {
		fmt.Fprintf(&b, "Failed chunks: %d\n", len(failures))
		limit := minInt(3, len(failures))
		for _, failure := range failures[:limit] {
			fmt.Fprintf(&b, "• %s\n", failure)
		}
		if len(failures) > limit {
			fmt.Fprintf(&b, "…and %d more\n", len(failures)-limit)
		}
	}
	if added == 0 {
		b.WriteString("\nNo contacts were added.")
	} else {
		b.WriteString("\nOpen CSV files summary to review the library.")
	}

	m := &tb.ReplyMarkup{}
	if added > 0 {
		inlineRow(m, tb.Btn{Text: "📄 CSV files summary", Data: "cc:s:0"})
	}
	inlineRow(m, tb.Btn{Text: "⬅ Customer contacts", Data: "cc:menu"})
	return c.Send(b.String(), m)
}

func (h *AdminHandler) allCSVFiles(ctx context.Context, workspaceID string) ([]services.BulkCSVFile, error) {
	client, err := h.csvForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	all := make([]services.BulkCSVFile, 0)
	offset := 0
	for {
		list, err := client.List(ctx, 100, offset)
		if err != nil {
			return nil, err
		}
		all = append(all, list.Files...)
		offset += len(list.Files)
		if len(list.Files) == 0 || int64(offset) >= list.Total {
			break
		}
	}
	return all, nil
}

func contactsTargets(files []services.BulkCSVFile) []services.BulkCSVFile {
	targets := make([]services.BulkCSVFile, 0)
	for _, file := range files {
		if file.RowCount < contactsFileCapacity {
			targets = append(targets, file)
		}
	}
	sort.SliceStable(targets, func(i, j int) bool {
		return targets[i].UpdatedAt.Before(targets[j].UpdatedAt)
	})
	return targets
}

func contactsSource(files []services.BulkCSVFile) *services.BulkCSVFile {
	var source *services.BulkCSVFile
	for index := range files {
		file := &files[index]
		if strings.TrimSpace(file.DefaultSender) == "" || strings.TrimSpace(file.DefaultContent) == "" {
			continue
		}
		if source == nil || file.UpdatedAt.After(source.UpdatedAt) {
			source = file
		}
	}
	return source
}

func contactsCSV(sender, content string, numbers []string) ([]byte, error) {
	buffer := new(bytes.Buffer)
	writer := csv.NewWriter(buffer)
	if err := writer.Write([]string{"FromPhoneNumber", "ToPhoneNumber", "Content"}); err != nil {
		return nil, err
	}
	for _, number := range numbers {
		if err := writer.Write([]string{sender, number, content}); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

var errContactsZipTooLarge = errors.New("contacts archive is too large")

func (h *AdminHandler) buildContactsZIP(ctx context.Context, workspaceID string, summary *services.BulkCSVSummary) ([]byte, error) {
	client, err := h.csvForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	buffer := new(bytes.Buffer)
	archive := zip.NewWriter(buffer)
	used := make(map[string]int)
	allContacts := new(bytes.Buffer)
	allWriter := csv.NewWriter(allContacts)
	if err := allWriter.Write([]string{"SourceFile", "FromPhoneNumber", "ToPhoneNumber", "Content"}); err != nil {
		return nil, err
	}

	for _, file := range summary.Files {
		data, filename, err := client.Export(ctx, file.ID)
		if err != nil {
			return nil, err
		}
		if filename == "" {
			filename = file.OriginalFilename
		}
		if filename == "" {
			filename = file.Name + ".csv"
		}
		entryName := uniqueZipName(used, filename)
		entry, err := archive.Create(entryName)
		if err != nil {
			return nil, err
		}
		if _, err = entry.Write(data); err != nil {
			return nil, err
		}
		appendAllContacts(allWriter, file.Name, data)
		if buffer.Len() > contactsZipLimit {
			return nil, errContactsZipTooLarge
		}
	}

	summaryBuffer := new(bytes.Buffer)
	summaryWriter := csv.NewWriter(summaryBuffer)
	if err := summaryWriter.Write([]string{
		"Name", "OriginalFilename", "Status", "RowCount", "ValidCount", "InvalidCount",
		"UniqueCount", "DuplicateCount", "CrossFileDuplicateCount", "ContentOverrideCount",
		"HasContent", "ContactColumn", "ContentColumn", "DefaultSender", "LastSentAt", "UpdatedAt",
	}); err != nil {
		return nil, err
	}
	for _, file := range summary.Files {
		lastSent := ""
		if file.LastSentAt != nil {
			lastSent = file.LastSentAt.UTC().Format(time.RFC3339)
		}
		if err := summaryWriter.Write([]string{
			file.Name, file.OriginalFilename, file.Status,
			strconv.Itoa(file.RowCount), strconv.Itoa(file.ValidCount), strconv.Itoa(file.InvalidCount),
			strconv.Itoa(file.UniqueCount), strconv.Itoa(file.DuplicateCount),
			strconv.Itoa(file.CrossFileDuplicateCount), strconv.Itoa(file.ContentOverrideCount),
			strconv.FormatBool(file.HasContent), file.ContactColumn, file.ContentColumn,
			file.DefaultSender, lastSent, file.UpdatedAt.UTC().Format(time.RFC3339),
		}); err != nil {
			return nil, err
		}
	}
	summaryWriter.Flush()
	if err := summaryWriter.Error(); err != nil {
		return nil, err
	}
	if err := writeZipEntry(archive, uniqueZipName(used, "summary.csv"), summaryBuffer.Bytes()); err != nil {
		return nil, err
	}

	allWriter.Flush()
	if err := allWriter.Error(); err != nil {
		return nil, err
	}
	if err := writeZipEntry(archive, uniqueZipName(used, "all-contacts.csv"), allContacts.Bytes()); err != nil {
		return nil, err
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	if buffer.Len() > contactsZipLimit {
		return nil, errContactsZipTooLarge
	}
	return buffer.Bytes(), nil
}

func appendAllContacts(writer *csv.Writer, source string, data []byte) {
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	rows, err := reader.ReadAll()
	if err != nil || len(rows) == 0 {
		return
	}
	header := rows[0]
	from, to, content := -1, -1, -1
	for index, name := range header {
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "fromphonenumber":
			from = index
		case "tophonenumber":
			to = index
		case "content":
			content = index
		}
	}
	if from < 0 || to < 0 || content < 0 {
		return
	}
	for _, row := range rows[1:] {
		if to >= len(row) || from >= len(row) || content >= len(row) {
			continue
		}
		_ = writer.Write([]string{source, row[from], row[to], row[content]})
	}
}

func writeZipEntry(archive *zip.Writer, name string, data []byte) error {
	entry, err := archive.Create(name)
	if err != nil {
		return err
	}
	_, err = entry.Write(data)
	return err
}

func uniqueZipName(used map[string]int, name string) string {
	cleaned := services.SafeFileName(name)
	if cleaned == "" {
		cleaned = "contacts.csv"
	}
	ext := filepath.Ext(cleaned)
	stem := strings.TrimSuffix(cleaned, ext)
	candidate := cleaned
	for index := 2; used[strings.ToLower(candidate)] > 0; index++ {
		candidate = fmt.Sprintf("%s-%d%s", stem, index, ext)
	}
	used[strings.ToLower(candidate)]++
	return candidate
}

func parseContactText(text string) []string {
	parts := strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';' || r == '\t'
	})
	values := make([]string, 0)
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		matches := contactPhonePattern.FindAllString(part, -1)
		if len(matches) == 0 {
			if !strings.ContainsAny(part, " \t") {
				values = append(values, part)
			}
			continue
		}
		for _, match := range matches {
			match = strings.Trim(match, " .,;:()")
			if match != "" {
				values = append(values, match)
			}
		}
	}
	return values
}

func contactNumbersFromCSV(data []byte) ([]string, error) {
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("cannot read the contact file: %v", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	column := contactPhoneColumn(rows[0])
	start := 1
	if column < 0 {
		if len(rows[0]) > 0 && looksLikeContactPhone(rows[0][0]) {
			column = 0
			start = 0
		} else {
			column = findContactPhoneColumn(rows)
			if column < 0 {
				return nil, fmt.Errorf("no phone number column was found in the contact file")
			}
		}
	}
	numbers := make([]string, 0)
	for _, row := range rows[start:] {
		if column >= len(row) {
			continue
		}
		value := strings.TrimSpace(row[column])
		if value != "" {
			numbers = append(numbers, value)
		}
	}
	return numbers, nil
}

func findContactPhoneColumn(rows [][]string) int {
	bestColumn := -1
	bestCount := 0
	for column := 0; column < len(rows[0]); column++ {
		count := 0
		for _, row := range rows[1:] {
			if column < len(row) && looksLikeContactPhone(row[column]) {
				count++
			}
		}
		if count > bestCount {
			bestColumn = column
			bestCount = count
		}
	}
	return bestColumn
}

func contactPhoneColumn(header []string) int {
	for index, name := range header {
		normalized := strings.ToLower(strings.TrimSpace(name))
		normalized = strings.NewReplacer(" ", "", "_", "", "-", "").Replace(normalized)
		switch normalized {
		case "phonenumber", "phone", "telephone", "mobile", "to", "tophone", "tophonenumber", "recipient", "contact":
			return index
		}
	}
	return -1
}

func looksLikeContactPhone(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return false
	}
	digits := 0
	for _, r := range value {
		switch {
		case unicode.IsDigit(r):
			digits++
		case r == '+' || r == '-' || r == '(' || r == ')' || r == '.' || unicode.IsSpace(r):
		default:
			return false
		}
	}
	return digits >= 7
}

func contactsErrorText(err error) string {
	var apiErr *services.BulkCSVAPIError
	if errors.As(err, &apiErr) && len(apiErr.Fields) > 0 {
		parts := make([]string, 0, len(apiErr.Fields))
		for key, values := range apiErr.Fields {
			parts = append(parts, key+": "+strings.Join(values, " "))
		}
		sort.Strings(parts)
		return truncateRunes(apiErr.Error()+" ("+strings.Join(parts, "; ")+")", 500)
	}
	return truncateRunes(err.Error(), 500)
}

func exportContactFilename(filename, fileID string) string {
	name := services.SafeFileName(filename)
	if name == "" {
		short := fileID
		if len(short) > 8 {
			short = short[:8]
		}
		name = "contacts-" + short + ".csv"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".csv") {
		name += ".csv"
	}
	return name
}

func displayOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func dashboardButton() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "🏠 Dashboard", Data: dashHome})
	return m
}

func menuButton() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	inlineRow(m, tb.Btn{Text: "⬅ Customer contacts", Data: "cc:menu"})
	return m
}
