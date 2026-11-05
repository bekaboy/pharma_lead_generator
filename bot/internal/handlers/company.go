package handlers

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/importer"
	"github.com/httpsms/telegram-bot/internal/keyboards"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

type CompanyHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
	// r2 is the object store for licences and product photos. It may be nil,
	// in which case uploads are refused with a clear message rather than
	// failing at storage time with a credentials error.
	r2 *services.R2Client
	// imports routes CSV and Excel uploads to the staged import flow, so a bulk
	// catalogue upload is previewed before it is written rather than applied
	// straight through. Optional: without it uploads fall back to the original
	// importer.
	imports *AdminHandler
	// admin lets /start route an operator to the dashboard. It is the same
	// handler WithImportHandler already attaches, so the wizard and the
	// dashboard share one instance.
	admin *AdminHandler
	// buyers routes a linked contact to the wholesaler menu instead of the
	// company registration conversation. Optional: without it /start falls back
	// to the company flow.
	buyers *BuyerHandler
	// importer routes a bound importer to their own menu.
	importer *ImporterHandler
}

// WithImporterHandler attaches the importer path to /start.
func (h *CompanyHandler) WithImporterHandler(importer *ImporterHandler) *CompanyHandler {
	h.importer = importer
	return h
}

// WithBuyerHandler attaches the wholesaler path to /start.
func (h *CompanyHandler) WithBuyerHandler(buyers *BuyerHandler) *CompanyHandler {
	h.buyers = buyers
	return h
}

// WithImportHandler attaches the staged import path to the upload router.
func (h *CompanyHandler) WithImportHandler(admin *AdminHandler) *CompanyHandler {
	h.imports = admin
	h.admin = admin
	return h
}

func NewCompanyHandler(bot *tb.Bot, supabase *services.SupabaseClient, fsm *fsm.Manager, r2 *services.R2Client) *CompanyHandler {
	return &CompanyHandler{
		bot:      bot,
		supabase: supabase,
		fsm:      fsm,
		r2:       r2,
	}
}

func (h *CompanyHandler) RegisterRoutes() {
	h.bot.Handle("/start", h.handleStart)
	h.bot.Handle(&tb.ReplyButton{Text: "🏢 Register Company"}, h.handleRegisterCompany)
	h.bot.Handle(&tb.ReplyButton{Text: "📦 Catalog"}, h.handleCatalog)
	h.bot.Handle(&tb.ReplyButton{Text: "➕ Add Medicine"}, h.handleAddMedicine)
	h.bot.Handle(&tb.ReplyButton{Text: "📤 Bulk Upload"}, h.handleBulkUpload)
	h.bot.Handle(&tb.ReplyButton{Text: "📊 Stock Alert"}, h.handleStockAlert)
	h.bot.Handle(&tb.ReplyButton{Text: "❌ Cancel"}, h.handleCancel)
	h.bot.Handle(&tb.ReplyButton{Text: "⏭️ Skip"}, h.handleSkip)
	h.bot.Handle(&tb.ReplyButton{Text: "❓ Help"}, h.handleHelp)
	// One router for every inbound file.
	//
	// telebot stores handlers in a map keyed by event name, so tb.OnDocument
	// has exactly one handler: registering HandleDocument for CSV and something
	// else for licences separately would mean the second silently replaced the
	// first. handleUpload fans out internally by file type instead.
	//
	// tb.OnPhoto is the other half: a camera tap or gallery pick arrives as a
	// photo, not a document, so without it the most natural way to photograph a
	// licence did nothing at all.
	h.bot.Handle(tb.OnDocument, h.handleUpload)
	h.bot.Handle(tb.OnPhoto, h.handleUpload)
}

// requireActiveCompany resolves the sender's organisation and enforces the
// approval gate. It sends the refusal itself and returns nil, so callers only
// need a nil check.
func (h *CompanyHandler) requireActiveCompany(ctx context.Context, c tb.Context) *services.Company {
	company, status, err := h.supabase.GetCompanyForChat(ctx, c.Sender().ID)
	if err != nil {
		c.Send("Could not look up your organisation. Try again shortly.")
		return nil
	}
	if company == nil {
		c.Send("You are not registered yet. Send /start <invite code>.")
		return nil
	}

	switch status {
	case services.CompanyActive:
		return company
	case services.CompanyPending:
		c.Send(fmt.Sprintf("⏳ *%s* is waiting for admin approval.\n\nYou'll get access as soon as it is approved.", company.Name))
	case services.CompanySuspended:
		c.Send(fmt.Sprintf("⏸ *%s* is suspended. Contact the administrator.", company.Name))
	default:
		c.Send(fmt.Sprintf("⚠️ *%s* is not active (%s).", company.Name, status))
	}
	return nil
}

func (h *CompanyHandler) handleStart(c tb.Context) error {
	// An operator pressing /start wants the dashboard, not the company
	// registration conversation. They are the one user for whom that flow is
	// meaningless: they do not own an organisation, they administer all of
	// them. Without this, /start answered "you are not registered yet" to the
	// person who manages every registration in the system.
	if h.admin != nil && h.admin.authz.IsAdmin(context.Background(), c.Sender().ID) {
		return h.admin.renderAdminEntry(c)
	}

	args := strings.Fields(c.Text())
	if len(args) > 1 {
		// A deep link carries a namespaced payload, an invite code does not.
		// Dispatching here is what keeps self-linking possible at all: this is
		// the only /start handler registered, since telebot stores handlers in
		// a map keyed by event name and a second registration would silently
		// replace this one.
		if _, ok := services.ParseSelfLink(args[1]); ok && h.imports != nil {
			return h.imports.handleSelfLink(c)
		}
		if token, ok := strings.CutPrefix(args[1], "i_"); ok && h.importer != nil {
			return h.importer.HandleInviteStart(c, token)
		}
		inviteCode := args[1]
		return h.startRegistration(c, inviteCode)
	}

	// A linked wholesaler pressing /start wants their offers, not a company
	// registration. The check must come after the deep-link branch above:
	// /start b_<phone> is how they become linked in the first place, and
	// /start <invite_code> is still a company registration.
	ctx := context.Background()
	if h.importer != nil {
		profile, err := h.supabase.FindImporterForChat(ctx, c.Sender().ID)
		if err == nil && profile != nil {
			return h.importer.RenderBoundMenu(c)
		}
	}
	if h.buyers != nil {
		buyer, err := h.supabase.FindBuyerByChatID(ctx, c.Sender().ID)
		if err == nil && buyer != nil {
			return h.buyers.RenderMenu(c)
		}
	}

	// Check if already registered
	company, status, err := h.supabase.GetCompanyForChat(ctx, c.Sender().ID)
	if err != nil {
		return c.Send("Error checking registration. Try again later.")
	}

	if company != nil {
		if status == services.CompanyPending {
			return c.Send(fmt.Sprintf(
				"⏳ *%s* is waiting for admin approval.\n\nYou'll be able to manage your catalogue as soon as it is approved.",
				company.Name), keyboards.RemoveKeyboard(), tb.ModeMarkdown)
		}
		return c.Send(
			fmt.Sprintf("Welcome back, %s! 👋\nYour invite code: %s", company.Name, company.InviteCode),
			keyboards.MainMenu(true),
		)
	}

	return c.Send(
		"Welcome! 📱\n\n"+
			"*Company owner?*\n"+
			"Send /register and enter your company name — an administrator approves it before you get access.\n\n"+
			"*Have an invite code?*\n"+
			"Send /start <invite_code>.",
		keyboards.RemoveKeyboard(),
		tb.ModeMarkdown,
	)
}

func (h *CompanyHandler) startRegistration(c tb.Context, inviteCode string) error {
	ctx := context.Background()

	company, err := h.supabase.GetCompanyByInviteCodeForSignup(ctx, inviteCode)
	if err != nil {
		return c.Send("Error verifying the invite code. Try again.")
	}
	if company == nil {
		return c.Send("Invalid invite code. Please check and try again.")
	}
	if company.TelegramChatID != 0 && company.TelegramChatID != c.Sender().ID {
		return c.Send("That organisation is already registered to another account.")
	}

	// Binding is separate from approval: the owner claims the organisation, then
	// an admin approves before any catalogue access is granted.
	if company.TelegramChatID == 0 {
		if err := h.supabase.BindCompanyChat(ctx, company.ID, c.Sender().ID); err != nil {
			return c.Send("Could not link your account: " + err.Error())
		}
	}

	return c.Send(fmt.Sprintf(
		"⏳ *%s* is now linked to your account and is waiting for admin approval.\n\nInvite code: `%s`\nYou'll get access shortly.",
		company.Name, company.InviteCode),
		keyboards.RemoveKeyboard(), tb.ModeMarkdown)
}

// handleRegisterCompany is the entry point for a company owner who wants to
// join. It offers self-registration first, because an owner without an invite
// code previously hit a dead end that only said "send an invite code".
func (h *CompanyHandler) handleRegisterCompany(c tb.Context) error {
	return c.Send(
		"🏢 *Join as a company*\n\n*New company?* Send /register and enter your company name — an administrator will approve it.\n\n*Got an invite code?* Send it below, or use /start <invite_code>.",
		keyboards.CancelKeyboard(),
		tb.ModeMarkdown,
	)
}

// HandleText is invoked by TextRouter, the sole owner of the free-text endpoint.
func (h *CompanyHandler) HandleText(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID
	text := strings.TrimSpace(c.Text())

	// Check FSM state
	inFlow, err := h.fsm.IsInFlow(ctx, userID)
	if err != nil {
		return c.Send("Error checking state.")
	}

	if inFlow {
		state, _ := h.fsm.GetCurrentState(ctx, userID)
		switch state {
		case fsm.StateCompanyRegister:
			return h.handleRegisterInput(c, text)
		case fsm.StateAddMedicine:
			return h.handleAddMedicineFlow(c, text)
		case fsm.StateBulkUpload:
			return h.handleBulkUploadFlow(c, text)
		default:
			return c.Send("Unknown state. Cancelling.", keyboards.MainMenu(true))
		}
	}

	// Handle button texts
	switch text {
	case "📦 Catalog":
		return h.handleCatalog(c)
	case "➕ Add Medicine":
		return h.handleAddMedicine(c)
	case "📤 Bulk Upload":
		return h.handleBulkUpload(c)
	case "📊 Stock Alert":
		return h.handleStockAlert(c)
	case "❌ Cancel":
		return h.handleCancel(c)
	case "⏭️ Skip":
		return h.handleSkip(c)
	}

	return nil // Ignore unhandled text
}

// handleRegisterInput consumes an invite code typed into the "Register Company"
// flow. It deliberately funnels through startRegistration so this path enforces
// exactly the same approval gate as /start <code>; previously it granted access
// immediately, letting anyone holding an unapproved invite code walk straight in.
func (h *CompanyHandler) handleRegisterInput(c tb.Context, text string) error {
	inviteCode := strings.TrimSpace(text)
	h.fsm.ClearState(context.Background(), c.Sender().ID)
	return h.startRegistration(c, inviteCode)
}

func (h *CompanyHandler) handleCatalog(c tb.Context) error {
	ctx := context.Background()

	company := h.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	medicines, err := h.supabase.ListMedicines(ctx, company.ID, services.MaxCatalogueLoad)
	if err != nil {
		return c.Send("Error loading catalog.")
	}

	if len(medicines) == 0 {
		return c.Send("📦 Catalog is empty.\nUse 'Add Medicine' to add products.", keyboards.MainMenu(true))
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("📦 *%s Catalog*\n\n", company.Name))
	for _, m := range medicines {
		expiry := ""
		if m.ExpiryDate != nil {
			expiry = fmt.Sprintf(" (Exp: %s)", m.ExpiryDate.Format("2006-01-02"))
		}
		sb.WriteString(fmt.Sprintf("• %s (%s) - %.2f ETB/%s [Stock: %d]%s\n",
			m.Name, m.Category, m.Price, m.Unit, m.StockQty, expiry))
	}
	sb.WriteString(fmt.Sprintf("\nTotal: %d products", len(medicines)))

	return c.Send(sb.String(), keyboards.MainMenu(true), tb.ModeMarkdown)
}

func (h *CompanyHandler) handleAddMedicine(c tb.Context) error {
	ctx := context.Background()
	company := h.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	// Importers use the shared 15-field builder so their rows start submitted
	// for review. The legacy flow remains reachable only by owners.
	if h.importer != nil {
		if profile, err := h.supabase.FindImporterForChat(ctx, c.Sender().ID); err == nil && profile != nil {
			return h.importer.StartAddProduct(c)
		}
	}

	if err := h.fsm.StartAddMedicine(ctx, c.Sender().ID); err != nil {
		return c.Send("Error starting flow.")
	}

	return c.Send(
		"➕ *Add New Medicine*\n\nStep 1/7: Enter medicine name:",
		keyboards.CancelKeyboard(),
		tb.ModeMarkdown,
	)
}

func (h *CompanyHandler) handleAddMedicineFlow(c tb.Context, text string) error {
	ctx := context.Background()
	userID := c.Sender().ID

	if text == "❌ Cancel" {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Cancelled.", keyboards.MainMenu(true))
	}

	response, err := h.fsm.HandleAddMedicineStep(ctx, userID, text)
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Error: "+err.Error(), keyboards.MainMenu(true))
	}

	if response == "__COMPLETE__" {
		data, _ := h.fsm.GetMedicineData(ctx, userID)
		company, _ := h.supabase.GetCompanyByChatID(ctx, c.Sender().ID)

		med := &services.Medicine{
			Name:       data["name"],
			Category:   data["category"],
			Unit:       data["unit"],
			Price:      parseFloat(data["price"]),
			StockQty:   parseInt(data["stock"]),
			ExpiryDate: parseDate(data["expiry"]),
			Notes:      data["notes"],
		}

		if err := h.supabase.CreateMedicine(ctx, company.ID, med); err != nil {
			h.fsm.ClearState(ctx, userID)
			return c.Send("Error saving: "+err.Error(), keyboards.MainMenu(true))
		}

		h.fsm.ClearState(ctx, userID)
		return c.Send(fmt.Sprintf("✅ Added: %s", data["name"]), keyboards.MainMenu(true))
	}

	return c.Send(response, keyboards.CancelKeyboard())
}

func (h *CompanyHandler) handleBulkUpload(c tb.Context) error {
	ctx := context.Background()
	company := h.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	return c.Send(
		"📤 *Bulk Upload*\n\nSend a CSV file with these columns:\n"+
			strings.Join(importer.ProductCatalogueColumns, ",")+"\n\n"+
			"A row needs a name, generic_name or equipment_name; brand alone is not enough. "+
			"Columns you leave out are preserved when updating an existing product.", keyboards.CancelKeyboard(),
		tb.ModeMarkdown,
	)
}

func (h *CompanyHandler) handleBulkUploadFlow(c tb.Context, text string) error {
	// CSV upload handled via document handler
	return nil
}

func (h *CompanyHandler) handleStockAlert(c tb.Context) error {
	return c.Send("📊 Stock alerts coming soon!", keyboards.MainMenu(true))
}

func (h *CompanyHandler) handleCancel(c tb.Context) error {
	ctx := context.Background()
	h.fsm.ClearState(ctx, c.Sender().ID)

	company, _ := h.supabase.GetCompanyByChatID(ctx, c.Sender().ID)
	registered := company != nil

	return c.Send("Cancelled.", keyboards.MainMenu(registered))
}

func (h *CompanyHandler) handleSkip(c tb.Context) error {
	ctx := context.Background()
	userID := c.Sender().ID
	fsmState, _ := h.fsm.GetState(ctx, userID)
	if fsmState == nil {
		return c.Send("No active flow.")
	}

	// Skip current step by sending empty input
	response, err := h.fsm.HandleAddMedicineStep(ctx, userID, "")
	if err != nil {
		h.fsm.ClearState(ctx, userID)
		return c.Send("Error: "+err.Error(), keyboards.MainMenu(true))
	}

	if response == "__COMPLETE__" {
		data, _ := h.fsm.GetMedicineData(ctx, userID)
		company, _ := h.supabase.GetCompanyByChatID(ctx, c.Sender().ID)
		med := &services.Medicine{
			Name:       data["name"],
			Category:   data["category"],
			Unit:       data["unit"],
			Price:      parseFloat(data["price"]),
			StockQty:   parseInt(data["stock"]),
			ExpiryDate: parseDate(data["expiry"]),
			Notes:      data["notes"],
		}
		if err := h.supabase.CreateMedicine(ctx, company.ID, med); err != nil {
			return c.Send("Error: "+err.Error(), keyboards.MainMenu(true))
		}
		h.fsm.ClearState(ctx, userID)
		return c.Send("✅ Added (with skipped fields)", keyboards.MainMenu(true))
	}

	return c.Send(response, keyboards.CancelKeyboard())
}

func (h *CompanyHandler) handleHelp(c tb.Context) error {
	help := `📱 *httpsms Company Bot Help*

*Commands:*
/start <code> - Register with invite code
📦 Catalog - View your products
➕ Add Medicine - Add new product (step-by-step)
📤 Bulk Upload - Upload CSV file
📊 Stock Alert - Set low-stock notifications

*CSV Format for Bulk Upload:*
generic_name,equipment_name,brand,dosage_form,strength,equipment_info,expiry,manufactured_country,price,bulk_price,bulk_min_qty,units_per_box,boxes_per_carton

*Tips:*
- Use Skip to skip optional fields
- Use Cancel to abort any flow
- Expiry format: YYYY-MM-DD`
	return c.Send(help, keyboards.MainMenu(true), tb.ModeMarkdown)
}

// ===================== Document Handler (CSV Upload) =====================

// downloadDocument fetches a Telegram document's bytes, bounded so a large
// upload cannot exhaust memory on a small instance.
func (h *CompanyHandler) downloadDocument(c tb.Context) ([]byte, error) {
	doc := c.Message().Document
	if doc == nil {
		return nil, fmt.Errorf("no document attached")
	}

	fileInfo, err := h.bot.FileByID(doc.FileID)
	if err != nil {
		return nil, fmt.Errorf("cannot read file info")
	}

	req, err := http.NewRequest(http.MethodGet,
		fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", h.bot.Token, fileInfo.FilePath), nil)
	if err != nil {
		return nil, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot download the file")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("telegram returned %d when downloading the file", resp.StatusCode)
	}

	const maxBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("cannot read the file")
	}
	return data, nil
}

// HandleDocument routes an upload by its header signature. A product catalogue
// and a contact list are written to different tables and never mixed: an
// earlier version validated catalogue headers but inserted contacts.
func (h *CompanyHandler) HandleDocument(c tb.Context) error {
	ctx := context.Background()

	doc := c.Message().Document
	if doc == nil || !strings.HasSuffix(strings.ToLower(doc.FileName), ".csv") {
		return c.Send("Please send a .csv file.")
	}

	company := h.requireActiveCompany(ctx, c)
	if company == nil {
		return nil
	}

	data, err := h.downloadDocument(c)
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	header, err := csvHeader(string(data))
	if err != nil {
		return c.Send("❌ " + err.Error())
	}

	switch {
	case importer.LooksLikeMedicines(header):
		return h.importMedicines(c, company, data)
	case importer.LooksLikeBuyers(header):
		return h.importContacts(c, company, data)
	}

	return c.Send(fmt.Sprintf(
		"❌ Unrecognised CSV.\n\n*Product catalogue* header:\n`%s`\n\n"+
			"A product row needs a name, generic_name or equipment_name; brand alone is not enough.\n\n"+
			"*Contact list* header:\n`%s`",
		strings.Join(importer.MedicineColumns, ","), strings.Join(importer.BuyerColumns, ",")))
}

func csvHeader(data string) ([]string, error) {
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(data, "\ufeff")))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	head, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("cannot read the CSV header: %v", err)
	}
	for i := range head {
		head[i] = strings.ToLower(strings.TrimSpace(head[i]))
	}
	return head, nil
}

func (h *CompanyHandler) importMedicines(c tb.Context, company *services.Company, data []byte) error {
	ctx := context.Background()

	res, err := importer.Medicines(string(data))
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	if len(res.Rows) == 0 {
		return c.Send("❌ No valid product rows found. Nothing was imported.")
	}

	imported := 0
	for i := range res.Rows {
		if err := h.supabase.CreateMedicine(ctx, company.ID, &res.Rows[i]); err != nil {
			res.Rejected = append(res.Rejected, importer.RowError{Row: i + 2, Msg: "database rejected the row"})
			continue
		}
		imported++
	}

	return c.Send(fmt.Sprintf("💊 *Catalogue import — %s*\n\n%s",
		company.Name, importer.Summary(fmt.Sprintf("%d products", imported), res)))
}

func (h *CompanyHandler) importContacts(c tb.Context, company *services.Company, data []byte) error {
	ctx := context.Background()

	res, err := importer.Buyers(string(data))
	if err != nil {
		return c.Send("❌ " + err.Error())
	}
	if len(res.Rows) == 0 {
		return c.Send("❌ No valid contacts found. Nothing was imported.")
	}

	if err := h.supabase.BulkInsertBuyers(ctx, company.ID, res.Rows); err != nil {
		return c.Send("❌ Import failed: " + err.Error())
	}

	return c.Send(fmt.Sprintf("👥 *Contact import — %s*\n\n%s",
		company.Name, importer.Summary(fmt.Sprintf("%d contacts", len(res.Rows)), res)))
}

func parseTags(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return []string{}
	}
	parts := strings.Split(s, ";")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func parseFloat(s string) float64 {
	f, _ := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
	return f
}

func parseInt(s string) int {
	i, _ := strconv.Atoi(strings.TrimSpace(s))
	return i
}

func parseDate(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return nil
	}
	return &t
}
