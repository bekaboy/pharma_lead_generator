package keyboards

import (
	tb "gopkg.in/telebot.v4"
)

func MainMenu(companyRegistered bool) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	if companyRegistered {
		m.Reply(
			m.Row(tb.Btn{Text: "📦 Catalog"}, tb.Btn{Text: "➕ Add Medicine"}),
			m.Row(tb.Btn{Text: "📤 Bulk Upload"}, tb.Btn{Text: "📊 Stock Alert"}),
			m.Row(tb.Btn{Text: "❓ Help"}),
		)
	} else {
		m.Reply(
			m.Row(tb.Btn{Text: "🏢 Register Company"}),
			m.Row(tb.Btn{Text: "❓ Help"}),
		)
	}
	return m
}

func CancelKeyboard() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	m.Reply(m.Row(tb.Btn{Text: "❌ Cancel"}))
	return m
}

func SkipKeyboard() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	m.Reply(m.Row(tb.Btn{Text: "⏭️ Skip"}, tb.Btn{Text: "❌ Cancel"}))
	return m
}

func ConfirmKeyboard() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	m.Reply(m.Row(tb.Btn{Text: "yes"}, tb.Btn{Text: "no"}))
	return m
}

func RemoveKeyboard() *tb.ReplyMarkup {
	return &tb.ReplyMarkup{RemoveKeyboard: true}
}

// Admin menu labels. They are constants so the router and the keyboard cannot
// drift apart.
const (
	AdminHomeLabel    = "🏠 Admin home"
	AdminOrgsLabel    = "🏢 Organisations"
	AdminImportsLabel = "📥 Imports"
	AdminReportsLabel = "📊 Reports"
	AdminStaffLabel   = "👥 Staff"
	AdminChannelLabel = "📣 Channel"
	AdminHelpLabel    = "❓ Admin help"
)

// AdminMenu is the persistent reply keyboard for operators. It is deliberately
// separate from the owner menu: an operator has no catalogue of their own, and
// the owner buttons would route them into a registration flow.
func AdminMenu() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	m.Reply(
		m.Row(tb.Btn{Text: AdminHomeLabel}, tb.Btn{Text: AdminOrgsLabel}),
		m.Row(tb.Btn{Text: AdminImportsLabel}, tb.Btn{Text: AdminReportsLabel}),
		m.Row(tb.Btn{Text: AdminStaffLabel}, tb.Btn{Text: AdminChannelLabel}),
		m.Row(tb.Btn{Text: AdminHelpLabel}),
	)
	return m
}
