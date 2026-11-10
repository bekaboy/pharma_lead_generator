package handlers

import (
	"context"
	"strings"

	"github.com/httpsms/telegram-bot/internal/fsm"
	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

type CallbackHandler struct {
	bot      *tb.Bot
	supabase *services.SupabaseClient
	fsm      *fsm.Manager
	admin    *AdminHandler
	// buyers owns the public b: namespace. Optional in tests that only exercise
	// the operator routes.
	buyers *BuyerHandler
}

func NewCallbackHandler(bot *tb.Bot, supabase *services.SupabaseClient, fsm *fsm.Manager, admin *AdminHandler, buyers *BuyerHandler) *CallbackHandler {
	return &CallbackHandler{
		bot:      bot,
		supabase: supabase,
		fsm:      fsm,
		admin:    admin,
		buyers:   buyers,
	}
}

func (h *CallbackHandler) RegisterRoutes() {
	h.bot.Handle(tb.OnCallback, h.handleCallback)
}

// callbackRoute is the resolved target for one callback payload.
type callbackRoute struct {
	// admin marks the operator-facing routes. The admin commands are all
	// registered through GuardAdmin, but telebot stores handlers by event name:
	// every inline button arrives at the single tb.OnCallback handler here.
	// Without this flag the admin views were only protected on the command
	// path, and any Telegram user who could see or guess a payload could page
	// through organisations, products and imports.
	admin   bool
	handler func(tb.Context, string) error
}

// routeFor classifies a callback payload. It is deliberately free of any
// request state so the authorization matrix can be tested directly.
func (h *CallbackHandler) routeFor(data string) (callbackRoute, bool) {
	switch {
	// telebot stores handlers in a map keyed by event name, so tb.OnCallback has
	// exactly one handler and every callback must be dispatched from here. The
	// admin views own the organisation callbacks.
	case strings.HasPrefix(data, "orgs:"), strings.HasPrefix(data, "org:"),
		strings.HasPrefix(data, "orge:"), strings.HasPrefix(data, "orgd:"):
		return callbackRoute{admin: true, handler: h.admin.handleOrgCallback}, true
	case strings.HasPrefix(data, "orgt:"):
		return callbackRoute{admin: true, handler: h.admin.handleOrgTypeCallback}, true
	case strings.HasPrefix(data, "orgskip:"):
		return callbackRoute{admin: true, handler: h.admin.handleOrgSetupSkipCallback}, true
	case data == cbAdminCancel:
		return callbackRoute{admin: true, handler: func(c tb.Context, _ string) error {
			return h.admin.handleDashboardCell(c, cbAdminCancel)
		}}, true
	case strings.HasPrefix(data, "orgp:"):
		return callbackRoute{admin: true, handler: h.admin.handleOrgProductsCallback}, true
	case strings.HasPrefix(data, "orgpc:"):
		return callbackRoute{admin: true, handler: h.admin.handleOrgProductCreateCallback}, true
	case strings.HasPrefix(data, "np:"):
		return callbackRoute{admin: true, handler: h.admin.handleNewProductCallback}, true
	case strings.HasPrefix(data, "npo:"):
		return callbackRoute{admin: true, handler: h.admin.handleNewProductCallback}, true
	case strings.HasPrefix(data, "orgr:"):
		return callbackRoute{admin: true, handler: h.admin.handleApprovalReviewCallback}, true
	case strings.HasPrefix(data, "pend:"):
		return callbackRoute{admin: true, handler: func(c tb.Context, d string) error {
			offset := services.ParseIntDefault(strings.TrimPrefix(d, "pend:"), 0)
			if err := c.Respond(&tb.CallbackResponse{}); err != nil {
				return err
			}
			return h.admin.renderPendingPage(c, context.Background(), "", offset)
		}}, true
	case strings.HasPrefix(data, "prde:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductEditCallback}, true
	case strings.HasPrefix(data, "praw:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductRawCallback}, true
	case strings.HasPrefix(data, "prdd:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductDeleteCallback}, true
	case strings.HasPrefix(data, "ptype:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductTypeCallback}, true
	case strings.HasPrefix(data, "own:"):
		// Public, like the buyer menu: the importer is resolved from the chat id
		// and the company is never taken from the payload.
		return callbackRoute{handler: h.admin.handleImporterCallback}, true
	case strings.HasPrefix(data, "b:"):
		// Public: the wholesaler pressing their own menu buttons. The buyer is
		// resolved from the chat id inside the handler, never from this payload.
		if h.buyers == nil {
			return callbackRoute{}, false
		}
		return callbackRoute{handler: h.buyers.HandleCallback}, true
	case strings.HasPrefix(data, services.CallbackLead+":"):
		// Not gated: this is the button the recipient presses, and they are by
		// definition not an operator.
		return callbackRoute{handler: h.admin.handleLeadCallback}, true
	case strings.HasPrefix(data, "imp:"):
		return callbackRoute{admin: true, handler: h.admin.handleImportCallback}, true
	case strings.HasPrefix(data, "bulkresume:"):
		return callbackRoute{admin: true, handler: h.admin.handleBulkResumeCallback}, true

	// The admin funnel: the dashboard menu, the onboarding stages, the import
	// templates, and the product builder's own buttons. All operator-only.
	case strings.HasPrefix(data, "dash:"):
		return callbackRoute{admin: true, handler: h.admin.handleDashboardCell}, true
	case strings.HasPrefix(data, "chn:"):
		return callbackRoute{admin: true, handler: h.admin.handleChannelCallback}, true
	case strings.HasPrefix(data, "rep:"):
		return callbackRoute{admin: true, handler: h.admin.handleReportCallback}, true
	case strings.HasPrefix(data, "cc:"):
		return callbackRoute{admin: true, handler: h.admin.handleContactsCallback}, true
	case strings.HasPrefix(data, "orgi:"):
		return callbackRoute{admin: true, handler: h.admin.handleOrgInviteCallback}, true
	case strings.HasPrefix(data, "appr:"), strings.HasPrefix(data, "rej:"):
		return callbackRoute{admin: true, handler: h.admin.handleApprovalCallback}, true
	case strings.HasPrefix(data, "staff:"):
		return callbackRoute{admin: true, handler: h.admin.handleStaffNavCallback}, true
	case strings.HasPrefix(data, "choice:"):
		return callbackRoute{admin: true, handler: h.admin.handleOnboardingChoice}, true
	case strings.HasPrefix(data, "tpl:"):
		return callbackRoute{admin: true, handler: h.admin.handleTemplateDownloadCallback}, true
	case strings.HasPrefix(data, "tplhelp:"):
		return callbackRoute{admin: true, handler: h.admin.handleTemplateHelpCallback}, true
	case strings.HasPrefix(data, "pnew:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductNewCallback}, true
	case strings.HasPrefix(data, "prodskip:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductSkipCallback}, true
	case strings.HasPrefix(data, "prodcancel:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductCancelCallback}, true
	case strings.HasPrefix(data, "prodreview:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductReviewCallback}, true
	case strings.HasPrefix(data, "ps:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductSearchPageCallback}, true
	case strings.HasPrefix(data, "prodimg:"):
		return callbackRoute{admin: true, handler: func(c tb.Context, _ string) error {
			return h.admin.handleProductImageSkipCallback(c)
		}}, true
	case strings.HasPrefix(data, cbProductList+":"),
		strings.HasPrefix(data, cbProductItem+":"),
		strings.HasPrefix(data, "proddup:"):
		return callbackRoute{admin: true, handler: h.admin.handleProductCallback}, true
	case data == "cancel":
		return callbackRoute{handler: func(c tb.Context, _ string) error { return h.handleCancel(c) }}, true
	default:
		return callbackRoute{}, false
	}
}

func (h *CallbackHandler) handleCallback(c tb.Context) error {
	data := c.Callback().Data

	route, ok := h.routeFor(data)
	if !ok {
		return c.Respond(&tb.CallbackResponse{Text: "Unknown action"})
	}
	if route.admin && !h.admin.authz.IsAdmin(context.Background(), c.Sender().ID) {
		return c.Respond(&tb.CallbackResponse{Text: "Not authorized", ShowAlert: true})
	}
	if route.admin {
		c = &editAwareContext{Context: c}
	}
	return route.handler(c, data)
}

func (h *CallbackHandler) handleCancel(c tb.Context) error {
	ctx := context.Background()
	h.fsm.ClearState(ctx, c.Sender().ID)
	return c.Respond(&tb.CallbackResponse{Text: "Cancelled"})
}
