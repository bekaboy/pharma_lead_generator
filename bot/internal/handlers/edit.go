package handlers

import (
	"errors"
	"strings"

	tb "gopkg.in/telebot.v4"
)

type editAwareContext struct {
	tb.Context
	edited bool
}

func (c *editAwareContext) Send(what interface{}, opts ...interface{}) error {
	if c.edited {
		return c.Context.Send(what, opts...)
	}

	text, ok := what.(string)
	if !ok || c.Callback() == nil {
		c.edited = true
		return c.Context.Send(what, opts...)
	}

	opts = editableMarkup(opts)
	err := c.Edit(text, opts...)
	switch {
	case err == nil:
		c.edited = true
		return nil
	case isNotModified(err):
		c.edited = true
		return nil
	case isEditFallback(err):
		c.edited = true
		return c.Context.Send(text, opts...)
	default:
		return err
	}
}

func editableMarkup(opts []interface{}) []interface{} {
	for i, opt := range opts {
		if markup, ok := opt.(*tb.ReplyMarkup); ok {
			if markup != nil {
				return opts
			}
			cloned := append([]interface{}(nil), opts...)
			cloned[i] = &tb.ReplyMarkup{}
			return cloned
		}
	}
	return append(opts, &tb.ReplyMarkup{})
}

func isNotModified(err error) bool {
	return errors.Is(err, tb.ErrMessageNotModified) ||
		errors.Is(err, tb.ErrSameMessageContent) ||
		strings.Contains(strings.ToLower(err.Error()), "message is not modified")
}

func isEditFallback(err error) bool {
	if errors.Is(err, tb.ErrBadContext) ||
		errors.Is(err, tb.ErrCantEditMessage) ||
		errors.Is(err, tb.ErrTooLongMessage) ||
		errors.Is(err, tb.ErrChatNotFound) ||
		errors.Is(err, tb.ErrNotFound) {
		return true
	}

	message := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"message is too old",
		"message to edit not found",
		"message can't be edited",
		"message cannot be edited",
		"message_edit_time_expired",
		"there is no text in the message to edit",
		"message is too long",
	} {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}
