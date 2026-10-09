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

func PromoterMenu() *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	m.Reply(
		m.Row(tb.Btn{Text: "📝 Compose Campaign"}, tb.Btn{Text: "📋 Campaigns"}),
		m.Row(tb.Btn{Text: "📊 Stats"}, tb.Btn{Text: "🏢 Companies"}),
		m.Row(tb.Btn{Text: "📢 Broadcast"}, tb.Btn{Text: "❓ Help"}),
	)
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
	m.Reply(m.Row(tb.Btn{Text: "✅ Yes"}, tb.Btn{Text: "❌ No"}))
	return m
}

func RemoveKeyboard() *tb.ReplyMarkup {
	return &tb.ReplyMarkup{RemoveKeyboard: true}
}