package handlers

import tb "gopkg.in/telebot.v4"

// inlineRow appends a row of inline buttons to a keyboard.
//
// This exists because telebot's ReplyMarkup.Inline does not append. It assigns:
//
//	func (r *ReplyMarkup) Inline(rows ...Row) {
//		...
//		r.InlineKeyboard = inlineKeys
//	}
//
// So calling it once per row silently keeps only the final row. Every
// multi-row keyboard in this bot was truncated to a single row as a result: the
// dashboard showed one row of buttons, and paginated lists lost their
// navigation whenever extra buttons were added after PageNav built the paging
// row. It reads as a missing button rather than as a bug, so it survived
// unnoticed for several builds.
//
// The assignment behaviour cannot be worked around from the call site, because
// there is no exported "append row" method. This appends to the exported field
// directly instead.
func inlineRow(m *tb.ReplyMarkup, buttons ...tb.Btn) {
	if m == nil || len(buttons) == 0 {
		return
	}
	row := make([]tb.InlineButton, 0, len(buttons))
	for _, b := range buttons {
		// Btn.Inline never returns nil, so a button with no destination at all
		// is accepted by telebot and then rendered dead. Dropping it here keeps
		// a typo from producing a button that silently does nothing.
		if !hasDestination(b) {
			continue
		}
		row = append(row, *b.Inline())
	}
	if len(row) > 0 {
		m.InlineKeyboard = append(m.InlineKeyboard, row)
	}
}

// inlineRows builds a keyboard from row sets in one call, for the common case
// where the whole layout is known at once.
func inlineRows(rowSets ...[]tb.Btn) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	for _, set := range rowSets {
		inlineRow(m, set...)
	}
	return m
}

// hasDestination reports whether a button leads anywhere.
func hasDestination(b tb.Btn) bool {
	return b.Data != "" || b.URL != "" || b.InlineQuery != "" || b.InlineQueryChat != "" ||
		b.WebApp != nil || b.Login != nil || b.CopyText != nil
}
