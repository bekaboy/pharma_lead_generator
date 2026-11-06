package handlers

import (
	"context"

	"github.com/httpsms/telegram-bot/internal/fsm"
	tb "gopkg.in/telebot.v4"
)

// TextRouter owns the free-text endpoint so company and admin conversations
// cannot both claim it. Only one handler may register tb.OnText, so routing is
// decided here based on the active FSM state.
type TextRouter struct {
	bot          *tb.Bot
	company      *CompanyHandler
	registration *registrationHandler
	admin        *AdminHandler
	fsm          *fsm.Manager
}

func NewTextRouter(bot *tb.Bot, company *CompanyHandler, registration *registrationHandler, admin *AdminHandler, manager *fsm.Manager) *TextRouter {
	return &TextRouter{bot: bot, company: company, registration: registration, admin: admin, fsm: manager}
}

func (r *TextRouter) Register() {
	r.bot.Handle(tb.OnText, r.Handle)
}

func (r *TextRouter) Handle(c tb.Context) error {
	if r.admin != nil {
		// "/org/setup acme" is documented in /help, but Telegram's command
		// token stops at the first slash and telebot matches \w+ only, so the
		// message arrives here as free text. Rewrite it to the canonical
		// spelling and hand it to the same dispatcher as "/org setup acme".
		if normalized, ok := normalizeOrgAlias(c.Text()); ok {
			c.Message().Text = normalized
			return r.admin.handleOrgCommand(c)
		}
		if handled, err := r.admin.handleMenuText(c); handled {
			return err
		}
	}

	state, err := r.fsm.GetCurrentState(context.Background(), c.Sender().ID)

	// Owner self-registration consumes the company name; it runs before the
	// company flows so "Adulis Pharmacy" is never mistaken for a menu choice.
	if r.registration != nil {
		if handled, err := r.registration.HandleSelfRegisterText(c); handled {
			return err
		}
	}

	// The admin builders consume free text too. They are routed here rather than
	// registered as a second tb.OnText handler, because telebot keys handlers by
	// event name and a second registration would silently replace this one and
	// break every other conversation.
	if err == nil {
		switch state {
		case fsm.StateCompanySetup:
			return r.admin.HandleText(c)
		case fsm.StateProductCreate, fsm.StateProductReview, fsm.StateProductImage:
			return r.admin.HandleText(c)
		case fsm.StateProductPaste:
			return r.admin.HandleProductPasteText(c)
		case fsm.StateProductRawEdit:
			return r.admin.HandleProductRawEditText(c)
		case fsm.StateContacts:
			return r.admin.HandleContactsText(c, c.Text())
		case fsm.StateContactsCheck:
			return r.admin.HandleContactsCheckText(c, c.Text())
		case fsm.StateOrgSearch:
			return r.admin.HandleOrgSearchText(c, c.Text())
		case fsm.StateStaffAdd:
			return r.admin.HandleStaffAddText(c, c.Text())
		case fsm.StateOrgEditField, fsm.StateProductEditField:
			return r.admin.HandleText(c)
		case fsm.StateProductSearch:
			return r.admin.HandleProductSearchText(c, c.Text())
		case fsm.StateOrgLicenceUpload:
			return r.admin.handleOrgLicenceUploadText(c, c.Text())
		}
	}

	return r.company.HandleText(c)
}
