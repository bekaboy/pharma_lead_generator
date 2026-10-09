package handlers

import (
	"context"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	tb "gopkg.in/telebot.v4"
)

// TextRouter owns the free-text endpoint so company and promoter conversations
// cannot both claim it. Only one handler may register tb.OnText, so routing is
// decided here based on the active FSM state.
type TextRouter struct {
	bot          *tb.Bot
	company      *CompanyHandler
	promoter     *PromoterHandler
	registration *registrationHandler
	fsm          *fsm.Manager
}

func NewTextRouter(bot *tb.Bot, company *CompanyHandler, promoter *PromoterHandler, registration *registrationHandler, manager *fsm.Manager) *TextRouter {
	return &TextRouter{bot: bot, company: company, promoter: promoter, registration: registration, fsm: manager}
}

func (r *TextRouter) Register() {
	r.bot.Handle(tb.OnText, r.Handle)
}

func (r *TextRouter) Handle(c tb.Context) error {
	// Promoter flows must win, otherwise a promoter part-way through a campaign
	// would have their replies swallowed by the company flow.
	state, err := r.fsm.GetCurrentState(context.Background(), c.Sender().ID)

	// Owner self-registration consumes the company name; it runs before the
	// company flows so "Adulis Pharmacy" is never mistaken for a menu choice.
	if r.registration != nil {
		if handled, err := r.registration.HandleSelfRegisterText(c); handled {
			return err
		}
	}

	if err == nil && strings.HasPrefix(state, "compose_") {
		return r.promoter.HandleText(c)
	}
	return r.company.HandleText(c)
}
