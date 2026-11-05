package handlers

import (
	"context"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

func (h *AdminHandler) startProductSearch(c tb.Context) error {
	if err := h.fsm.SetState(context.Background(), c.Sender().ID, fsm.StateProductSearch, nil, 0); err != nil {
		return c.Send("❌ Could not start the search.")
	}
	return c.Send("🔍 *Product search*\n\nSend a product name, brand, generic name, manufacturer, equipment name, or text from a pasted product.",
		adminPromptKeyboard(""), tb.ModeMarkdown)
}

func (h *AdminHandler) HandleProductSearchText(c tb.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return c.Send("Send a product name, brand, generic name, manufacturer, equipment name, or text from a pasted product.",
			adminPromptKeyboard(""), tb.ModeMarkdown)
	}
	if err := h.fsm.SetState(context.Background(), c.Sender().ID, fsm.StateProductSearch,
		map[string]string{"search": text}, 0); err != nil {
		return c.Send("❌ Could not save the search.")
	}
	return h.searchProductsPage(c, text, 0)
}

func (h *AdminHandler) handleProductSearchPageCallback(c tb.Context, data string) error {
	ctx := context.Background()
	state, err := h.fsm.GetState(ctx, c.Sender().ID)
	if err != nil || state == nil || state.State != fsm.StateProductSearch ||
		strings.TrimSpace(state.Data["search"]) == "" {
		if err := c.Respond(&tb.CallbackResponse{Text: "That search expired. Start again."}); err != nil {
			return err
		}
		return h.startProductSearch(c)
	}
	offset := services.ParseIntDefault(strings.TrimPrefix(data, "ps:"), 0)
	if err := c.Respond(&tb.CallbackResponse{}); err != nil {
		return err
	}
	return h.searchProductsPage(c, state.Data["search"], offset)
}
