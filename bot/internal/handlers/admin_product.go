package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Product browsing and CRUD, admin-driven.
//
// Callback state is carried in the callback data itself rather than held
// server-side. At a catalogue of tens of thousands of products, storing "which
// filter and which page am I on" in Redis would mean a restart loses the
// operator's place and a stale keyboard could act on someone else's view. The
// payload is small enough to fit Telegram's 64-byte limit using the short ids
// from migration 008, so the state travels with the button instead.
//
//	prod:<orgShort|->:<filter>:<offset>    list navigation
//	prd:<productShort>:<action>            per-product actions
const (
	cbProductList = "prod"
	cbProductItem = "prd"
	cbAllOrgs     = "-"
)

// productFilters maps the catalogue chips to a ProductQuery filter.
type productFilter struct {
	code  string
	label string
	apply func(*services.ProductQuery)
}

func productFilters() []productFilter {
	return []productFilter{
		{code: "all", label: "📦 All", apply: func(q *services.ProductQuery) {}},
		{code: "stock", label: "✅ In stock", apply: func(q *services.ProductQuery) { q.InStockOnly = true }},
		{code: "noimg", label: "🖼 No image", apply: func(q *services.ProductQuery) { q.MissingImageOnly = true }},
		{code: "exp", label: "⚠️ Expiring", apply: func(q *services.ProductQuery) {
			// The clearance window that matters commercially: stock within
			// 90 days of expiry is what a distributor needs to move.
			cutoff := time.Now().AddDate(0, 0, 90)
			q.ExpiringBefore = &cutoff
		}},
	}
}

func lookupProductFilter(code string) (productFilter, bool) {
	for _, f := range productFilters() {
		if f.code == code {
			return f, true
		}
	}
	return productFilter{}, false
}

func (h *AdminHandler) registerProductRoutes(g tb.MiddlewareFunc) {
	h.bot.Handle("/products", g(h.handleProductsCommand))
	h.bot.Handle("/product", g(h.handleProductCommand))
	h.bot.Handle("/product/add", g(h.handleProductAdd))
	h.bot.Handle("/product/new", g(h.handleProductNewCommand))
	h.bot.Handle("/product/find", g(h.handleProductFind))
	h.bot.Handle("/product/dup", g(h.handleProductMissingImages))
}

// productListSpec is the decoded form of a prod: callback payload.
type productListSpec struct {
	orgShort string
	filter   productFilter
	offset   int
}

func encodeProductList(orgShort, filterCode string, offset int) string {
	return fmt.Sprintf("%s:%s:%s:%d", cbProductList, orgShort, filterCode, offset)
}

func decodeProductList(data string) (productListSpec, bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 4 || parts[0] != cbProductList {
		return productListSpec{}, false
	}
	filter, ok := lookupProductFilter(parts[2])
	if !ok {
		return productListSpec{}, false
	}
	offset, err := strconv.Atoi(parts[3])
	if err != nil || offset < 0 {
		return productListSpec{}, false
	}
	org := parts[1]
	if org == cbAllOrgs {
		org = ""
	}
	return productListSpec{orgShort: org, filter: filter, offset: offset}, true
}

// buildProductQuery turns a decoded spec into a query.
func (h *AdminHandler) buildProductQuery(ctx context.Context, workspaceID string, spec productListSpec) services.ProductQuery {
	q := services.ProductQuery{
		WorkspaceID: workspaceID,
		Offset:      spec.offset,
		Limit:       callbackPageSize,
	}
	spec.filter.apply(&q)
	if spec.orgShort != "" {
		if comp, err := h.supabase.ResolveCompanyInWorkspace(ctx, workspaceID, spec.orgShort); err == nil {
			q.CompanyID = comp.ID
		}
	}
	return q
}

// handleProductsCommand: /products [org] [page]
func (h *AdminHandler) handleProductsCommand(c tb.Context) error {
	ctx := context.Background()
	a := args(c)

	orgShort := cbAllOrgs
	pageWords := []string{}

	if len(a) > 0 {
		// A word that resolves to an organisation scopes the list to it.
		if comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), a[0]); err == nil {
			orgShort = services.ShortID(comp.ID)
			pageWords = a[1:]
		} else {
			pageWords = a
		}
	}

	offset := 0
	if len(pageWords) > 0 {
		offset = services.ParsePaging(pageWords).Offset
	}
	return h.renderProductList(c, productListSpec{orgShort: orgShort, filter: productFilters()[0], offset: offset})
}

func (h *AdminHandler) renderProductList(c tb.Context, spec productListSpec) error {
	ctx := context.Background()
	ws := h.workspaceID(c)
	page, err := h.supabase.FindProducts(ctx, h.buildProductQuery(ctx, ws, spec))
	if err != nil {
		return c.Send("Could not load the catalogue.")
	}

	orgLabel := "all organisations"
	if spec.orgShort != "" {
		if comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), spec.orgShort); err == nil {
			orgLabel = escapeMD(comp.Name)
		}
	}

	if page.Empty() {
		return c.Send(fmt.Sprintf("No products for %s under %s.", orgLabel, spec.filter.label))
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "📦 *%s* — %s — %s\n\n", orgLabel, spec.filter.label, page.Range())
	for _, p := range page.Items {
		stock := fmt.Sprintf("%d in stock", p.StockQty)
		if p.StockQty == 0 {
			stock = "*out of stock*"
		}
		img := "🖼"
		if !p.HasImage {
			img = "  "
		}
		expiry := ""
		if p.ExpiryDate != nil {
			expiry = " · exp " + p.ExpiryDate.Format("2006-01")
		}
		fmt.Fprintf(&sb, "%s *%s*\n   %s · %.2f ETB · %s%s\n   `%s`\n\n",
			img, productLabel(p), escapeMD(p.CompanyName), p.Price, stock, expiry,
			services.ShortID(p.ID))
	}

	markup := productListMarkup(spec, page)
	return SendChunked(c, sb.String(), markup, tb.ModeMarkdown)
}

// productLabel renders a product the way an operator reads it: the name first,
// then the detail that distinguishes one strength from another. Without the
// strength and form, "Paracetamol" and "Paracetamol Syrup" are indistinguishable.
func productLabel(p services.MedicineListItem) string {
	parts := []string{escapeMD(p.Name)}
	if p.Strength != "" {
		parts = append(parts, escapeMD(p.Strength))
	}
	if p.DosageForm != "" {
		parts = append(parts, escapeMD(p.DosageForm))
	}
	return strings.Join(parts, " ")
}

func productListMarkup(spec productListSpec, page services.Page[services.MedicineListItem]) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}

	// Filter chips. Every chip re-renders from page one, because staying on
	// page 7 of a filter that has 3 results would show an empty list.
	var chips []tb.Btn
	for _, f := range productFilters() {
		mark := "▫️"
		if f.code == spec.filter.code {
			mark = "◉"
		}
		chips = append(chips, tb.Btn{
			Text: mark + " " + f.label,
			Data: encodeProductList(spec.orgShort, f.code, 0),
		})
	}
	inlineRow(markup, chips...)

	if page.HasPrev() || page.HasNext() {
		var nav []tb.Btn
		if page.HasPrev() {
			nav = append(nav, tb.Btn{Text: "◀️", Data: encodeProductList(spec.orgShort, spec.filter.code, page.PrevOffset())})
		}
		if page.HasNext() {
			nav = append(nav, tb.Btn{Text: "▶️", Data: encodeProductList(spec.orgShort, spec.filter.code, page.NextOffset())})
		}
		inlineRow(markup, nav...)
	}
	return markup
}

func (h *AdminHandler) handleProductFind(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage: `/product find <name|brand|generic|manufacturer|pasted text>`")
	}
	return h.searchProducts(c, strings.Join(a, " "))
}

func (h *AdminHandler) searchProducts(c tb.Context, search string) error {
	return h.renderProductSearch(c, search, 0, false)
}

func (h *AdminHandler) searchProductsPage(c tb.Context, search string, offset int) error {
	return h.renderProductSearch(c, search, offset, true)
}

func (h *AdminHandler) renderProductSearch(c tb.Context, search string, offset int, paged bool) error {
	ctx := context.Background()
	ws := h.workspaceID(c)

	page, err := h.supabase.SearchProducts(ctx, ws, search, offset, callbackPageSize)
	if err != nil {
		return Screen{Text: "❌ Search failed.", Markup: errorButtons(dashProductSearch)}.Send(c)
	}
	if page.Empty() {
		if offset > 0 {
			return h.renderProductSearch(c, search, 0, paged)
		}
		return Screen{
			Text:   fmt.Sprintf("🔍 No product matches %q.", search),
			Markup: nextStepHint("🔍 Search again", dashProductSearch),
		}.Send(c)
	}

	heading := "Exact matches"
	if page.Items[0].MatchKind == "closest" {
		heading = "Closest matches"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔍 *%q* — %s — %s\n\n", escapeMD(search), heading, page.Range())
	for _, p := range page.Items {
		sb.WriteString(productSearchLine(p, search))
	}
	return SendChunked(c, sb.String(), productSearchMarkup(page, paged), tb.ModeMarkdown)
}

func productSearchLine(p services.ProductSearchResult, search string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%s*\n   %s", productLabel(p.MedicineListItem), escapeMD(p.CompanyName))
	if location := strings.TrimSpace(p.CompanyLocation); location != "" {
		fmt.Fprintf(&sb, " · %s", escapeMD(location))
	}
	sb.WriteString("\n")
	if phone := strings.TrimSpace(p.CompanyPhone); phone != "" {
		fmt.Fprintf(&sb, "   📞 %s\n", escapeMD(phone))
	}
	price := services.PriceText(p.Price)
	if price == "" {
		price = "price not set"
	}
	stock := services.StockText(p.StockQty)
	if stock == "" {
		stock = "out of stock"
	}
	fmt.Fprintf(&sb, "   %s · %s\n   `%s`\n", price, stock, services.ShortID(p.ID))
	if snippet := rawTextMatchSnippet(p, search); snippet != "" {
		fmt.Fprintf(&sb, "   📝 %s\n", escapeMD(snippet))
	}
	sb.WriteString("\n")
	return sb.String()
}

func rawTextMatchSnippet(p services.ProductSearchResult, search string) string {
	search = strings.TrimSpace(search)
	if search == "" || strings.TrimSpace(p.RawText) == "" {
		return ""
	}
	needle := strings.ToLower(search)
	for _, field := range []string{p.Name, p.Brand, p.GenericName, p.Manufacturer, p.EquipmentName, p.EquipmentInfo} {
		if strings.Contains(strings.ToLower(field), needle) {
			return ""
		}
	}
	return snippetAround(p.RawText, search, 200)
}

func snippetAround(text, search string, limit int) string {
	flat := strings.Join(strings.Fields(text), " ")
	runes := []rune(flat)
	if len(runes) <= limit {
		return flat
	}
	idx := strings.Index(strings.ToLower(flat), strings.ToLower(search))
	if idx < 0 {
		return string(runes[:limit]) + "…"
	}
	start := len([]rune(flat[:idx])) - limit/3
	if start < 0 {
		start = 0
	}
	end := start + limit
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-limit)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

func productSearchMarkup(page services.Page[services.ProductSearchResult], paged bool) *tb.ReplyMarkup {
	markup := &tb.ReplyMarkup{}
	for _, p := range page.Items {
		inlineRow(markup,
			tb.Btn{Text: "📦 " + truncateLabel(p.Name), Data: "prde:" + services.ShortID(p.ID) + ":raw"},
			tb.Btn{Text: "🏢 " + truncateLabel(p.CompanyName), Data: "org:" + services.ShortID(p.CompanyID) + ":view"},
		)
	}
	if paged && (page.HasPrev() || page.HasNext()) {
		var nav []tb.Btn
		if page.HasPrev() {
			nav = append(nav, tb.Btn{Text: "◀️", Data: fmt.Sprintf("ps:%d", page.PrevOffset())})
		}
		if page.HasNext() {
			nav = append(nav, tb.Btn{Text: "▶️", Data: fmt.Sprintf("ps:%d", page.NextOffset())})
		}
		inlineRow(markup, nav...)
	}
	inlineRow(markup, tb.Btn{Text: "🔍 Search again", Data: dashProductSearch})
	inlineRow(markup, backRow()...)
	return markup
}

// handleProductMissingImages is the bulk-attach worklist. At tens of thousands
// of products it is not practical to add a photo by hand, so the operator is
// handed exactly the rows that still lack one.
func (h *AdminHandler) handleProductMissingImages(c tb.Context) error {
	ctx := context.Background()
	paging := services.ParsePaging(args(c))
	ws := h.workspaceID(c)

	page, err := h.supabase.FindProducts(ctx, services.ProductQuery{
		WorkspaceID:      ws,
		MissingImageOnly: true,
		Offset:           paging.Offset,
		Limit:            paging.Limit,
	})
	if err != nil {
		return c.Send("Could not load the worklist.")
	}
	if page.Empty() {
		return c.Send("🎉 Every product has an image.")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "🖼 *Products still missing an image* — %s\n\n", page.Range())
	for _, p := range page.Items {
		fmt.Fprintf(&sb, "*%s*\n   %s\n   `%s`\n\n",
			productLabel(p), escapeMD(p.CompanyName), services.ShortID(p.ID))
	}

	markup := &tb.ReplyMarkup{}
	if page.HasPrev() || page.HasNext() {
		var nav []tb.Btn
		if page.HasPrev() {
			nav = append(nav, tb.Btn{Text: "◀️", Data: "proddup:prev"})
		}
		if page.HasNext() {
			nav = append(nav, tb.Btn{Text: "▶️", Data: "proddup:next"})
		}
		inlineRow(markup, nav...)
	}
	return SendChunked(c, sb.String(), markup, tb.ModeMarkdown)
}

// handleProductAdd: /product add <org> <name> [price] [stock]
func (h *AdminHandler) handleProductAdd(c tb.Context) error {
	a := args(c)
	if len(a) < 2 {
		return c.Send("Usage: `/product add <org> <name> [price] [stock]`\n\n" +
			"Example: `/product add acme Paracetamol 500mg 12.50 300`\n" +
			"An org is a short id, a full id, an invite code, or a name prefix.")
	}

	ctx := context.Background()
	comp, err := h.supabase.ResolveCompany(ctx, h.workspaceID(c), a[0])
	if err != nil {
		// Fall back to a name search, since typing a 12-character id for a
		// quick entry is friction the operator does not need.
		found, searchErr := h.supabase.FindCompanies(ctx, services.CompanyQuery{
			WorkspaceID: h.workspaceID(c), Search: a[0], Offset: 0, Limit: 1,
		})
		if searchErr != nil || found.Empty() {
			return c.Send(fmt.Sprintf("No organisation matches %q.", a[0]))
		}
		comp = &services.Company{ID: found.Items[0].ID, Name: found.Items[0].Name}
	}

	in := services.NewProduct{CompanyID: comp.ID, Name: a[1]}
	if len(a) > 2 {
		in.Price = services.ParsePrice(a[2])
	}
	if len(a) > 3 {
		in.StockQty = services.ParseIntDefault(a[3], 0)
	}

	created, err := h.supabase.CreateProduct(ctx, in, c.Sender().ID)
	if err != nil {
		if strings.Contains(err.Error(), "already has") {
			return c.Send("❌ " + err.Error())
		}
		return c.Send("❌ " + err.Error())
	}
	return h.showProductDetail(c, created)
}

// handleProductCommand dispatches /product <ref> <verb> [value].
func (h *AdminHandler) handleProductCommand(c tb.Context) error {
	a := args(c)
	if len(a) == 0 {
		return c.Send("Usage:\n" +
			"`/product find <term>` — search every organisation\n" +
			"`/product add <org> <name> [price] [stock]` — create\n" +
			"`/product <id>` — details\n" +
			"`/product <id> set <field> <value>` — edit\n" +
			"`/product <id> del` — delete\n" +
			"`/product dup` — products with no image\n\n" +
			"Fields: `" + strings.Join(services.EditableProductFields(), "`, `") + "`")
	}

	ctx := context.Background()
	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), a[0])
	if err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send(fmt.Sprintf("No product matches %q.", a[0]))
		}
		return c.Send("Could not load that product.")
	}

	verb := "show"
	if len(a) > 1 {
		verb = strings.ToLower(a[1])
	}

	switch verb {
	case "show":
		return h.showProductDetail(c, product)
	case "set", "edit":
		return h.productSetField(c, product, a[2:])
	case "photo", "img":
		return h.showProductPhotoPrompt(c, product)
	case "del", "delete":
		return h.productDelete(c, product)
	default:
		return c.Send(fmt.Sprintf("Unknown action %q. Use set or del.", verb))
	}
}

func (h *AdminHandler) productSetField(c tb.Context, product *services.MedicineListItem, rest []string) error {
	ctx := context.Background()

	if len(rest) < 2 {
		return c.Send("Usage: `/product <id> set <field> <value>`\n\nFields: `" +
			strings.Join(services.EditableProductFields(), "`, `") + "`")
	}

	field := strings.ToLower(rest[0])
	value := strings.TrimSpace(strings.Join(rest[1:], " "))

	if _, err := h.supabase.UpdateProduct(ctx, product.CompanyID, product.ID,
		c.Sender().ID, map[string]string{field: value}); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			return c.Send("That product no longer exists.")
		}
		return c.Send("❌ " + err.Error())
	}

	// Re-read so the card reflects the change rather than the stale row.
	updated, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), services.ShortID(product.ID))
	if err != nil {
		return h.showProductDetail(c, product)
	}
	return h.showProductDetail(c, updated)
}

func (h *AdminHandler) productDelete(c tb.Context, product *services.MedicineListItem) error {
	ctx := context.Background()
	if err := h.supabase.DeleteProduct(ctx, product.CompanyID, product.ID, c.Sender().ID); err != nil {
		return c.Send("❌ " + err.Error())
	}
	return c.Send(fmt.Sprintf("🗑 *%s* deleted from %s.",
		productLabel(*product), escapeMD(product.CompanyName)), tb.ModeMarkdown)
}

func (h *AdminHandler) showProductDetail(c tb.Context, p *services.MedicineListItem) error {
	if p == nil {
		return c.Send("Product not found.")
	}

	// Remember this product so a photo the operator attaches next lands on it.
	_ = h.fsm.SetActiveProduct(context.Background(), c.Sender().ID, services.ShortID(p.ID))
	_ = h.fsm.SetActiveOrg(context.Background(), c.Sender().ID, services.ShortID(p.CompanyID))

	var sb strings.Builder
	fmt.Fprintf(&sb, "💊 *%s*\n", productLabel(*p))
	fmt.Fprintf(&sb, "ID: `%s`\n", services.ShortID(p.ID))
	fmt.Fprintf(&sb, "Organisation: *%s* (`%s`)\n", escapeMD(p.CompanyName), services.ShortID(p.CompanyID))

	if p.Brand != "" {
		fmt.Fprintf(&sb, "Brand: %s\n", escapeMD(p.Brand))
	}
	if p.GenericName != "" {
		fmt.Fprintf(&sb, "Generic: %s\n", escapeMD(p.GenericName))
	}
	if p.Manufacturer != "" {
		fmt.Fprintf(&sb, "Manufacturer: %s\n", escapeMD(p.Manufacturer))
	}
	if p.PackSize != "" {
		fmt.Fprintf(&sb, "Pack: %s\n", escapeMD(p.PackSize))
	}
	if p.Category != "" {
		fmt.Fprintf(&sb, "Category: %s\n", escapeMD(p.Category))
	}

	sb.WriteString("\n")
	fmt.Fprintf(&sb, "Price: *%.2f ETB*%s\n", p.Price, escapeMD(unitSuffix(p.Unit)))
	stock := fmt.Sprintf("%d", p.StockQty)
	if p.StockQty == 0 {
		stock = "*0 — out of stock*"
	}
	fmt.Fprintf(&sb, "Stock: %s\n", stock)

	if p.ExpiryDate != nil {
		expiry := p.ExpiryDate.Format("2006-01-02")
		if days := daysUntil(*p.ExpiryDate); days < 0 {
			expiry += " 🔴 EXPIRED"
		} else if days <= 90 {
			expiry += fmt.Sprintf(" ⚠️ %d days", days)
		}
		fmt.Fprintf(&sb, "Expiry: %s\n", expiry)
	}

	if p.RxRequired {
		sb.WriteString("Prescription only: *yes*\n")
	}
	if !p.HasImage {
		sb.WriteString("Image: *none yet*\n")
	}
	if p.PromotionStatus != "" && p.PromotionStatus != "draft" {
		fmt.Fprintf(&sb, "Review: %s\n", p.PromotionStatus)
	}
	if p.Notes != "" {
		fmt.Fprintf(&sb, "\n%s\n", escapeMD(p.Notes))
	}

	short := services.ShortID(p.ID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit", Data: fmt.Sprintf("%s:%s:edit", cbProductItem, short)},
		tb.Btn{Text: "🖼 Add product image", Data: fmt.Sprintf("%s:%s:img", cbProductItem, short)},
	)
	if raw, err := h.supabase.ProductRawText(context.Background(), p.ID); err == nil && strings.TrimSpace(raw) != "" {
		inlineRow(markup, tb.Btn{Text: "📄 Original text", Data: "prde:" + short + ":raw"})
	}
	inlineRow(markup,
		tb.Btn{Text: "🗑 Delete", Data: fmt.Sprintf("%s:%s:del", cbProductItem, short)},
	)
	return c.Send(sb.String(), markup, tb.ModeMarkdown)
}

func unitSuffix(unit string) string {
	if unit == "" {
		return ""
	}
	return " / " + unit
}
