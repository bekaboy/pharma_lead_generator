package handlers

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Import templates. Until now the only description of the import format was a
// wall of column names in /import, which the operator had to transcribe into a
// spreadsheet by hand and get exactly right. Handing out a filled-in header row
// turns that from recall into copy-paste, and a mistake in a header name is
// otherwise silent: the file uploads, the column is ignored, and the data is
// quietly lost.

// templateKind selects which template to render.
type templateKind string

const (
	templateProducts templateKind = "products"
	templateContacts templateKind = "contacts"
)

func parseTemplateKind(s string) (templateKind, bool) {
	switch templateKind(strings.ToLower(strings.TrimSpace(s))) {
	case templateProducts:
		return templateProducts, true
	case templateContacts:
		return templateContacts, true
	default:
		return "", false
	}
}

// handleTemplateDownloadCallback serves `tpl:<kind>:<format>` from the inline
// buttons that offer both encodings side by side.
func (h *AdminHandler) handleTemplateDownloadCallback(c tb.Context, data string) error {
	parts := strings.Split(strings.TrimPrefix(data, "tpl:"), ":")
	if len(parts) != 2 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad request", ShowAlert: true})
	}

	kind, ok := parseTemplateKind(parts[0])
	if !ok {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown template", ShowAlert: true})
	}
	format := services.TemplateFormat(strings.ToLower(parts[1]))

	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.sendTemplate(c, kind, format)
}

func (h *AdminHandler) sendTemplate(c tb.Context, kind templateKind, format services.TemplateFormat) error {
	var (
		data []byte
		name string
		err  error
	)
	if kind == templateContacts {
		data, name, err = services.ContactTemplate(format)
	} else {
		data, name, err = services.ProductTemplate(format)
	}
	if err != nil {
		return c.Send("❌ Could not build the template: " + err.Error())
	}

	doc := &tb.Document{
		File:     tb.FromReader(bytes.NewReader(data)),
		FileName: name,
		MIME:     templateMIME(format),
		Caption:  templateCaption(kind, format),
	}
	if err := c.Send(doc); err != nil {
		return fmt.Errorf("send template: %w", err)
	}

	// The file alone does not say what to do next, and the operator has no way
	// to know a follow-up message is expected.
	return c.Send(h.templateFollowUp(c, kind))
}

func templateMIME(format services.TemplateFormat) string {
	if format == services.FormatXLSX {
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	}
	return "text/csv"
}

func templateCaption(kind templateKind, format services.TemplateFormat) string {
	if kind == templateContacts {
		return "Contacts template — fill in and send it back."
	}
	return "Products template — fill in and send it back."
}

func (h *AdminHandler) templateFollowUp(c tb.Context, kind templateKind) string {
	noun := "products"
	if kind == templateContacts {
		noun = "contacts"
	}

	org, _ := h.orgFor(context.Background(), c)
	msg := fmt.Sprintf("📝 Fill in the template and send the file back here.\n" +
		"I will show you what would be imported before anything is written.")

	markup := &tb.ReplyMarkup{}
	row := []tb.Btn{{Text: "📋 Column reference", Data: "tplhelp:" + string(kind)}}
	if org != nil {
		row = append(row, tb.Btn{Text: "🏢 " + truncateLabel(org.Name), Data: "org:" + services.ShortID(org.ID) + ":view"})
	}
	inlineRow(markup, row...)

	if kind == templateProducts {
		msg += fmt.Sprintf("\n\nA row needs a name, generic_name or equipment_name; brand alone is not enough. "+
			"Only the name fields are required. Columns you leave out are preserved when updating an existing product. "+
			"Add %s to send them to customers.", noun)
	} else {
		msg += "\n\nOnly `phone_number` is required, with the country code."
		msg += "\nConsent is never changed by a file: a contact who opted out stays opted out."
	}
	return msg
}

// handleTemplateHelpCallback prints the column reference for one template.
//
// The bot's message body is capped at 4096 characters, which the full product
// column list fits inside, so it is sent as text rather than a second file.
func (h *AdminHandler) handleTemplateHelpCallback(c tb.Context, data string) error {
	kind, ok := parseTemplateKind(strings.TrimPrefix(data, "tplhelp:"))
	if !ok {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown template", ShowAlert: true})
	}
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}

	cols := services.ProductTemplateColumns
	title := "📦 *Products — columns*\nA row needs a name, generic_name or equipment_name; brand alone is not enough. " +
		"Columns you leave out are preserved on update.\n"
	if kind == templateContacts {
		cols = services.ContactTemplateColumns
		title = "👥 *Contacts — columns*\nOnly `phone_number` is required.\n"
	}

	var b strings.Builder
	b.WriteString(title)
	for _, col := range cols {
		required := ""
		if strings.Contains(col.Note, "REQUIRED") {
			required = " ⭐"
		}
		fmt.Fprintf(&b, "\n`%s`%s — %s", col.Name, required, col.Note)
	}

	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "📄 CSV", Data: "tpl:" + string(kind) + ":csv"},
		tb.Btn{Text: "📊 Excel", Data: "tpl:" + string(kind) + ":xlsx"},
	)
	return c.Send(b.String(), markup)
}

// handleTemplateCommand backs `/import/template [products|contacts] [csv|xlsx]`,
// so the templates are reachable without a button and are usable from a group.
func (h *AdminHandler) handleTemplateCommand(c tb.Context) error {
	a := args(c)
	kind := templateProducts
	if len(a) > 0 {
		parsed, ok := parseTemplateKind(a[0])
		if !ok {
			return c.Send("Usage: `/import/template [products|contacts] [csv|xlsx]`")
		}
		kind = parsed
	}
	format := services.FormatCSV
	if len(a) > 1 {
		format = services.TemplateFormat(strings.ToLower(a[1]))
	}
	return h.sendTemplate(c, kind, format)
}

// truncateLabel shortens a name to fit a button, counting runes rather than
// bytes. A byte slice cuts a multi-byte name mid-character and leaves a
// replacement character in the button text.
func truncateLabel(s string) string {
	const limit = 48
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-1]) + "…"
}
