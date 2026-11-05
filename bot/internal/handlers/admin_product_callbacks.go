package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// handleProductCallback dispatches the catalogue inline buttons.
//
// The payload carries the whole view state (organisation, filter, offset) rather
// than a reference to server-side state, so a restart mid-browse loses nothing
// and a stale keyboard cannot act on a view another operator is looking at.
func (h *AdminHandler) handleProductCallback(c tb.Context, data string) error {
	ctx := context.Background()

	switch {
	case strings.HasPrefix(data, cbProductList+":"):
		spec, ok := decodeProductList(data)
		if !ok {
			return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
		}
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.renderProductList(c, spec)

	case strings.HasPrefix(data, "proddup:"):
		direction := strings.TrimPrefix(data, "proddup:")
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		offset := 0
		if direction == "next" {
			offset = callbackPageSize
		}
		ws := h.workspaceID(c)
		page, err := h.supabase.FindProducts(ctx, services.ProductQuery{
			WorkspaceID:      ws,
			MissingImageOnly: true,
			Offset:           offset,
			Limit:            callbackPageSize,
		})
		if err != nil || page.Empty() {
			return c.Send("No more products in the worklist.")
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

	case strings.HasPrefix(data, cbProductItem+":"):
		return h.handleProductItemCallback(c, data, ctx)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}

func (h *AdminHandler) handleProductItemCallback(c tb.Context, data string, ctx context.Context) error {
	parts := strings.Split(data, ":")
	if len(parts) != 3 {
		return c.Respond(&tb.CallbackResponse{Text: "Bad action"})
	}
	short, action := parts[1], parts[2]

	product, err := h.supabase.ProductByShortID(ctx, h.workspaceID(c), short)
	if errors.Is(err, services.ErrNotFound) {
		return c.Respond(&tb.CallbackResponse{Text: "Product not found", ShowAlert: true})
	}
	if err != nil {
		return c.Respond(&tb.CallbackResponse{Text: "Lookup failed", ShowAlert: true})
	}

	switch action {
	case "edit":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showProductEditMenu(c, product)

	case "img":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.showProductPhotoPrompt(c, product)

	case "del":
		if err := c.Respond(&tb.CallbackResponse{}); err != nil {
			return err
		}
		return h.confirmProductDelete(c, product)

	default:
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
}
