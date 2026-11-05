package handlers

import (
	"github.com/httpsms/telegram-bot/internal/keyboards"
	tb "gopkg.in/telebot.v4"
)

// The command reference the operator can actually find.
//
// Every command below is registered, so the list is a description of the bot
// rather than an aspiration: a help screen that names commands which do not
// exist is worse than none, because the operator concludes the bot is broken
// rather than that they misremembered.
func (h *AdminHandler) handleHelp(c tb.Context) error {
	return c.Send(helpText, keyboards.AdminMenu(), tb.ModeMarkdown)
}

// helpText is a package-level constant so a test can hold it to the set of
// commands that are actually registered.
const helpText = `📖 *Commands*

*Getting around*
` + "`/start`" + ` — dashboard (or register with an invite code)
` + "`/admin`" + ` — back to the dashboard
` + "`/help`" + ` — this list

*Organisations*
` + "`/orgs`" + ` — organisations, alphabetical and paged
` + "`/org`" + ` — one organisation: edit, licence, products, delete
` + "`/org/setup`" + ` — finish a half-completed setup
` + "`/licences`" + ` — organisations missing a licence document

*Products and imports*
` + "`/products`" + ` — the catalogue
` + "`/product`" + ` — one product: edit fields, add an image
` + "`/product/new`" + ` — build one product by hand
` + "`/import`" + ` — upload a CSV or XLSX file
` + "`/import/template`" + ` — download an import template
` + "`/products/pending`" + ` — what an organisation submitted
• *Customer contacts* — the dashboard button opens the saved CSV library

*Operations*
` + "`/report`" + ` — organisation reports
` + "`/leads`" + ` — recent quotes, callbacks and replies
` + "`/importer`" + ` — suppliers, their link and catalogue freshness
` + "`/channel`" + ` — manage channels/groups and publish approved products

*People and system*
` + "`/staff`" + ` — admins
` + "`/digest`" + ` — send today's operator summary now
` + "`/stats`" + ` — workspace statistics (phones, messages, CSV)
` + "`/retry <id>`" + ` — retry a failed/expired message
` + "`/webhook/test`" + ` — recent inbound webhook payloads
` + "`/send`" + ` — send SMS now or schedule (see /help send)

*Messaging*
` + "`/send <contact> <msg>`" + ` — send SMS immediately
` + "`/send at <RFC3339> <contact> <msg>`" + ` — schedule SMS for later

*What the system guarantees*
• Consent is per channel: an SMS opt-in is not a Telegram opt-in
• A STOP reply is recorded immediately and blocks future sends
• Quotes, callbacks and replies appear in /leads and organisation reports`
