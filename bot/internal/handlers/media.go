package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Telegram upload handling for licences and product photos.
//
// Two separate Telegram events feed this: tb.OnDocument for a file attached with
// a filename, and tb.OnPhoto for a camera or gallery pick. OnPhoto was
// previously unregistered, so tapping the camera to photograph a licence did
// nothing at all -- the most natural way to send a photographed permit was
// silently dropped on the floor.

// telegramDownloadTimeout bounds a single file fetch. The API gives a bot a
// 20 MB ceiling, so a request that has not completed well inside that is stuck.
const telegramDownloadTimeout = 60 * time.Second

// uploadClient is a dedicated client with a timeout. The previous document path
// used http.DefaultClient, which has no timeout at all: a hung Telegram
// connection would pin the handler goroutine indefinitely.
var uploadClient = &http.Client{Timeout: telegramDownloadTimeout}

// handleUpload routes any inbound file to the right place.
//
// Routing is by MIME type and extension rather than by which menu item the
// operator pressed, because an upload is a file and the user should not have to
// first pick a mode for it.
func (h *CompanyHandler) handleUpload(c tb.Context) error {
	ctx := context.Background()

	if doc := c.Message().Document; doc != nil {
		return h.routeDocument(c, ctx, doc)
	}
	if photo := c.Message().Photo; photo != nil {
		return h.routePhoto(c, ctx, photo)
	}
	return nil
}

func (h *CompanyHandler) routeDocument(c tb.Context, ctx context.Context, doc *tb.Document) error {
	name := SafeTelegramName(doc.FileName)

	// A document sent while checking customer contacts belongs to that flow,
	// even though it is also a spreadsheet. It must not fall through to the
	// staged catalogue import.
	if h.imports != nil && h.imports.awaitingContactsCheck(ctx, c.Sender().ID) {
		if !h.imports.authz.IsAdmin(ctx, c.Sender().ID) {
			return c.Send("Only administrators can check customer contacts.")
		}
		return h.imports.HandleContactsCheckDocument(c)
	}

	// A spreadsheet or text file is a catalogue or contact list. Those go
	// through the staged import path so a bulk upload is previewed before it is
	// written, rather than applied straight through.
	if isSpreadsheet(name, doc.MIME) {
		if h.imports != nil {
			// Import staging writes to the shared catalogue and contact tables
			// for whichever organisation is active. This branch is reached from
			// the open OnDocument router rather than from a guarded command, so
			// without a check here any Telegram user could stage a bulk import.
			if !h.imports.authz.IsAdmin(ctx, c.Sender().ID) {
				return c.Send("Only administrators can upload catalogue or contact files.")
			}
			return h.imports.handleImportUpload(c)
		}
		return h.HandleDocument(c)
	}

	if h.r2 == nil {
		return c.Send("⚠️ File storage is not configured on this server, so uploads are unavailable.")
	}

	company, ok := h.orgFor(ctx, c)
	if !ok {
		return nil
	}

	if !services.IsAllowedMIME(doc.MIME) {
		return c.Send(fmt.Sprintf("❌ `%s` files are not accepted.\n\n"+
			"Send a **PDF**, **PNG** or **JPEG**. Product catalogues and contact "+
			"lists go up as CSV or Excel.", name))
	}

	data, err := downloadTelegramFile(h.bot, doc.FileID, services.MaxMediaBytes)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	// The setup wizard asks for a JPG/PNG licence, and Telegram sends a JPG/PNG
	// document without the photo flag. Route by the open question before MIME,
	// otherwise the licence upload is mistaken for a product image.
	if h.admin != nil && h.admin.awaitingLicenceUpload(ctx, c.Sender().ID, company.ID) {
		return h.attachLicence(c, ctx, company, name, doc.MIME, data)
	}

	kind := services.MediaKindFor(doc.MIME)
	if kind == "" {
		return c.Send("❌ That file type is not accepted.")
	}

	// A licence belongs to the organisation; a product image belongs to the
	// product that is currently open. The old document path told the operator to
	// type a command even though the product was already selected.
	if kind == services.KindLicense {
		return h.attachLicence(c, ctx, company, name, doc.MIME, data)
	}
	if kind == services.KindProductImage {
		if !isProductImageMIME(doc.MIME) {
			return c.Send("❌ Product images must be JPG or PNG.")
		}
		return h.attachProductPhoto(c, ctx, company, name, doc.MIME, data)
	}
	return c.Send("❌ That file type is not accepted.")
}

func (h *CompanyHandler) routePhoto(c tb.Context, ctx context.Context, photo *tb.Photo) error {
	if h.r2 == nil {
		return c.Send("⚠️ File storage is not configured on this server, so uploads are unavailable.")
	}

	company, ok := h.orgFor(ctx, c)
	if !ok {
		return nil
	}

	// Telegram resizes uploads to at most 10 MB / 1280px on the largest edge, so
	// a photo is always within the inline limit.
	data, err := downloadTelegramFile(h.bot, photo.FileID, services.MaxImageBytes)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	// A photographed licence during the setup wizard is still a licence. The
	// document path branches on MIME; a camera pick arrives as a photo and used
	// to be treated as a product image, which failed because no product was
	// open yet.
	if h.admin != nil && h.admin.awaitingLicenceUpload(ctx, c.Sender().ID, company.ID) {
		return h.attachLicence(c, ctx, company, "licence.jpg", "image/jpeg", data)
	}

	return h.attachProductPhoto(c, ctx, company, "photo.jpg", "image/jpeg", data)
}

// orgContext resolves the organisation an operator's upload belongs to.
//
// The bot is admin-only, so an upload is attributed to the administrator rather
// than to an organisation's own chat. A chat bound to an organisation wins;
// otherwise the organisation the operator most recently opened is used, which
// is the natural reading of "attach the file I am looking at".
//
// Shared by the media and import paths, which is why it is a free function.
// picker is the keyboard shown when no organisation can be inferred. It is
// supplied by the caller because this is a free function and cannot build one
// itself, and the AdminHandler method is what knows how.
func orgContext(ctx context.Context, c tb.Context, supabase *services.SupabaseClient, manager *fsm.Manager, picker *tb.ReplyMarkup) (*services.Company, bool) {
	if company, _, err := supabase.GetCompanyForChat(ctx, c.Sender().ID); err == nil && company != nil {
		return company, true
	}

	orgShort := manager.ActiveOrgShort(ctx, c.Sender().ID)
	if orgShort == "" {
		_ = c.Send("Which organisation is this for?\n\nPick one below, then attach the file.", picker)
		return nil, false
	}

	ws, err := supabase.GetWorkspaceByTelegramID(ctx, c.Sender().ID)
	if err != nil {
		_ = c.Send("I could not work out which workspace you belong to. Ask an administrator to re-add you.", picker)
		return nil, false
	}
	company, err := supabase.ResolveCompany(ctx, ws.ID, orgShort)
	if err != nil {
		_ = c.Send("I lost track of which organisation you were working on. Pick one below.", picker)
		return nil, false
	}
	return company, true
}

func (h *CompanyHandler) attachLicence(c tb.Context, ctx context.Context, company *services.Company, fileName, contentType string, data []byte) error {
	media, err := h.supabase.StoreMedia(ctx, h.r2, services.NewUpload{
		CompanyID:  company.ID,
		OwnerType:  services.OwnerCompany,
		OwnerID:    company.ID,
		Kind:       services.KindLicense,
		FileName:   fileName,
		MIMEType:   contentType,
		Data:       data,
		Public:     false, // a licence is never publicly readable
		UploadedBy: c.Sender().ID,
	})
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	if h.admin != nil {
		if h.admin.atLicenceStep(ctx, c.Sender().ID, company.ID) {
			return h.admin.finishCompanySetup(c, ctx, c.Sender().ID, company.ID,
				services.ShortID(company.ID), "Licence attached.")
		}
		h.admin.clearLicenceUploadState(ctx, c.Sender().ID)
	}

	msg := fmt.Sprintf("📄 *Licence stored* for *%s*\n\nFile: %s (%s)",
		escapeMD(company.Name), media.FileName, humanSize(media.SizeBytes))
	if url, err := h.supabase.MediaURL(ctx, h.r2, media); err == nil {
		// The link is signed on demand and expires; it is never stored.
		msg += fmt.Sprintf("\n\n[Open licence](%s)\n_This link expires in %d minutes._",
			url, int(services.PresignExpiry.Minutes()))
	}
	msg += "\n\nUse *View licence* to check the permit details."

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📄 View licence", Data: "org:" + services.ShortID(company.ID) + ":lic"},
		homeButton(),
	)
	return c.Send(msg, markup, tb.ModeMarkdown)
}

func (h *CompanyHandler) attachProductPhoto(c tb.Context, ctx context.Context, company *services.Company, fileName, contentType string, data []byte) error {
	if !isProductImageMIME(contentType) {
		return c.Send("❌ Product images must be JPG or PNG.")
	}

	// A photo is attached to a specific product. The product is whatever the
	// administrator last opened, which is the natural reading of "photograph the
	// thing I am looking at".
	productShort := h.fsm.ActiveProductShort(ctx, c.Sender().ID)
	if productShort == "" {
		return c.Send("🖼 Open a product first — use *Products* on an organisation — then attach the photo.",
			h.pickerOrDefault(c))
	}

	product, err := h.supabase.ProductByShortID(ctx, h.admin.workspaceID(c), productShort)
	if errors.Is(err, services.ErrNotFound) {
		return c.Send("I can't find that product any more. Open it again and resend the photo.")
	}
	if err != nil {
		return c.Send("Could not load that product.")
	}

	media, err := h.supabase.StoreMedia(ctx, h.r2, services.NewUpload{
		CompanyID:  product.CompanyID,
		OwnerType:  services.OwnerMedicine,
		OwnerID:    product.ID,
		Kind:       services.KindProductImage,
		FileName:   fileName,
		MIMEType:   contentType,
		Data:       data,
		Public:     true, // product photos must render inside Telegram messages
		UploadedBy: c.Sender().ID,
	})
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	if h.admin != nil {
		state, stateErr := h.admin.fsm.GetState(ctx, c.Sender().ID)
		if stateErr == nil && state != nil && state.State == fsm.StateProductImage &&
			state.Data["product_short"] == productShort {
			return h.admin.finishProductImage(c, ctx, c.Sender().ID)
		}
	}

	msg := fmt.Sprintf("🖼 Product image attached to *%s*\n\n%v · %s",
		escapeMD(product.Name), escapeMD(product.CompanyName), humanSize(media.SizeBytes))
	if url, err := h.supabase.MediaURL(ctx, h.r2, media); err == nil {
		msg += fmt.Sprintf("\n\n[Open image](%s)", url)
	}
	return c.Send(msg, tb.ModeMarkdown)
}

func isProductImageMIME(contentType string) bool {
	return contentType == "image/jpeg" || contentType == "image/png"
}

// downloadTelegramFile fetches a file through the bot API, bounded by max.
//
// A package function rather than a method so both the media and the import
// upload paths share one bounded, timeout-guarded download.
func downloadTelegramFile(bot *tb.Bot, fileID string, max int64) ([]byte, error) {
	fileInfo, err := bot.FileByID(fileID)
	if err != nil {
		return nil, errors.New("could not read the file details from Telegram")
	}

	// Telegram's own limit for bot downloads is 20 MB; checking it up front
	// produces a clear message instead of a truncated read.
	if fileInfo.FileSize > max {
		return nil, fmt.Errorf("that file is %d MB; the limit is %d MB",
			fileInfo.FileSize>>20, max>>20)
	}

	url := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", bot.Token, fileInfo.FilePath)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("could not build the download request")
	}

	resp, err := uploadClient.Do(req)
	if err != nil {
		return nil, errors.New("could not download the file from Telegram")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Telegram returned %d when downloading the file", resp.StatusCode)
	}

	// Read one byte past the limit so an oversized file is detected rather than
	// silently truncated into a corrupt image.
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, errors.New("the download was interrupted")
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("that file is larger than the %d MB limit", max>>20)
	}
	return data, nil
}

// isSpreadsheet identifies the file types the CSV importer accepts.
func isSpreadsheet(fileName, contentType string) bool {
	if strings.HasSuffix(strings.ToLower(fileName), ".csv") ||
		strings.HasSuffix(strings.ToLower(fileName), ".xlsx") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "text/csv", "application/csv", "text/plain",
		"application/vnd.ms-excel",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return true
	}
	return false
}

// SafeTelegramName normalises a filename reported by Telegram.
func SafeTelegramName(name string) string {
	cleaned := services.SafeFileName(name)
	if cleaned == "" {
		return "file"
	}
	return cleaned
}

// GuessMIME falls back to the extension when Telegram reports no type.
func GuessMIME(fileName, reported string) string {
	if services.IsAllowedMIME(reported) {
		return reported
	}
	byExt := mime.TypeByExtension(strings.ToLower(filepathExt(fileName)))
	if services.IsAllowedMIME(byExt) {
		return byExt
	}
	return reported
}

func filepathExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// sniffImageMIME reads the magic bytes so a file's real type is used rather
// than whatever the client claimed. Telegram is the only uploader here, so this
// is defence in depth rather than the primary check.
func sniffImageMIME(data []byte) string {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		return "image/png"
	case bytes.HasPrefix(head, []byte("RIFF")) && bytes.Contains(head[:12], []byte("WEBP")):
		return "image/webp"
	case bytes.HasPrefix(head, []byte("%PDF")):
		return "application/pdf"
	default:
		return ""
	}
}

// orgFor resolves the organisation the operator is working on.
func (h *CompanyHandler) orgFor(ctx context.Context, c tb.Context) (*services.Company, bool) {
	return orgContext(ctx, c, h.supabase, h.fsm, h.pickerOrDefault(c))
}

// pickerOrDefault lets the company-side handlers reuse the admin organisation
// picker. It falls back to onboarding buttons when no admin handler is attached,
// which is the standalone-company configuration.
func (h *CompanyHandler) pickerOrDefault(c tb.Context) *tb.ReplyMarkup {
	if h.admin == nil {
		return onboardingButtons()
	}
	return h.admin.orgPicker(c)
}

// orgPicker offers the organisations as buttons, so "which organisation is this
// for" is answered by pressing one rather than by recalling a short id.
func (h *AdminHandler) orgPicker(c tb.Context) *tb.ReplyMarkup {
	ctx := context.Background()
	page, err := h.supabase.FindCompanies(ctx, services.CompanyQuery{
		WorkspaceID: h.workspaceID(c), Limit: 20,
	})
	if err != nil || page.Empty() {
		return onboardingButtons()
	}
	m := &tb.ReplyMarkup{}
	for _, o := range page.Items {
		inlineRow(m, tb.Btn{Text: truncateLabel(o.Name), Data: "org:" + services.ShortID(o.ID) + ":view"})
	}
	inlineRow(m, backRow()...)
	return m
}
