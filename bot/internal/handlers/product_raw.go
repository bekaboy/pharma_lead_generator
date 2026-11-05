package handlers

import (
	"context"
	"fmt"
	"html"
	"strings"
	"unicode/utf8"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

func (h *AdminHandler) showProductRaw(c tb.Context, product *services.MedicineListItem) error {
	ctx := context.Background()
	raw, err := h.supabase.ProductRawText(ctx, product.ID)
	if err != nil {
		if err == services.ErrNotFound {
			return c.Send("That product no longer exists.")
		}
		return c.Send("Could not load the original text.")
	}
	mode := "stored"
	if strings.TrimSpace(raw) == "" {
		raw = services.SynthesizeRawBlock(product)
		mode = "synthesized"
	}
	if strings.TrimSpace(raw) == "" {
		return c.Send("This product has no text to show. Use the field-by-field editor.")
	}

	short := services.ShortID(product.ID)
	orgShort := services.ShortID(product.CompanyID)
	markup := &tb.ReplyMarkup{}
	inlineRow(markup,
		tb.Btn{Text: "✏️ Edit this text", Data: "praw:" + short + ":edit"},
		tb.Btn{Text: "🧩 Field-by-field", Data: "prde:" + short + ":menu"},
	)
	inlineRow(markup, tb.Btn{Text: "↩ Back", Data: "orgp:" + orgShort + ":view:0"})

	text := rawDisplayHTML(product.Name, raw, mode)
	if utf8.RuneCountInString(text) <= telegramMessageLimit {
		return c.Send(text, markup, tb.ModeHTML)
	}
	plain := rawDisplayPlain(product.Name, raw, mode)
	if utf8.RuneCountInString(plain) <= telegramMessageLimit {
		return c.Send(plain, markup)
	}
	return SendChunked(c, plain, markup)
}

func rawDisplayPlain(name, raw, mode string) string {
	heading := "📄 Original text"
	note := ""
	if mode == "synthesized" {
		heading = "📄 Original text (generated)"
		note = "\n\nNo pasted source was stored, so this block was built from the product fields. Editing it will save it as the original text."
	}
	return fmt.Sprintf("%s — %s%s\n\n%s", heading, name, note, raw)
}

func rawDisplayHTML(name, raw, mode string) string {
	heading := "📄 Original text"
	note := ""
	if mode == "synthesized" {
		heading = "📄 Original text (generated)"
		note = "\n\nNo pasted source was stored, so this block was built from the product fields. Editing it will save it as the original text."
	}
	return fmt.Sprintf("<b>%s — %s</b>%s\n\n<pre>%s</pre>",
		heading, html.EscapeString(name), html.EscapeString(note), html.EscapeString(raw))
}
