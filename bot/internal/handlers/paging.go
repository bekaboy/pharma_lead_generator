package handlers

import (
	"fmt"
	"strings"

	"github.com/httpsms/telegram-bot/internal/services"
	tb "gopkg.in/telebot.v4"
)

// Telegram refuses a message longer than 4096 characters, and several list
// handlers build their text by concatenating every row. With a handful of
// organisations that fits; with hundreds it does not, and the failure is
// confusing rather than loud -- the bot simply does not reply, which looks the
// same to the operator as the bot being down.
const telegramMessageLimit = 4096

// Chunk splits text into Telegram-sized pieces on line boundaries.
//
// Splitting on newlines matters: a catalogue row or an organisation line is a
// unit the operator reads, and chopping one mid-row produces something that
// looks like a separate entry. A single line longer than the limit is
// hard-split, since otherwise it would loop forever.
func Chunk(text string, limit int) []string {
	if limit <= 0 {
		limit = telegramMessageLimit
	}
	if len(text) <= limit {
		return []string{text}
	}

	var out []string
	var current strings.Builder

	for _, line := range strings.Split(text, "\n") {
		if len(line) > limit {
			// Flush whatever is buffered before dealing with the oversized
			// line, so its pieces are not glued onto the previous row.
			if current.Len() > 0 {
				out = append(out, current.String())
				current.Reset()
			}
			for len(line) > limit {
				out = append(out, line[:limit])
				line = line[limit:]
			}
			current.WriteString(line)
			continue
		}

		if current.Len() > 0 && current.Len()+1+len(line) > limit {
			out = append(out, current.String())
			current.Reset()
		}
		if current.Len() > 0 {
			current.WriteString("\n")
		}
		current.WriteString(line)
	}

	if current.Len() > 0 {
		out = append(out, current.String())
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// SendChunked sends text, splitting it if it would exceed Telegram's limit.
//
// The keyboard and mode are attached to the final chunk only: repeating the
// keyboard on every page of a long list invites the operator to act on a
// partial view.
func SendChunked(c tb.Context, text string, opts ...interface{}) error {
	chunks := Chunk(text, telegramMessageLimit)
	for i, chunk := range chunks {
		if i == len(chunks)-1 {
			return c.Send(chunk, opts...)
		}
		// Mark the continuation so a truncated list reads as truncated rather
		// than as the whole result.
		if err := c.Send(chunk + fmt.Sprintf("\n\n…continued (%d/%d)", i+2, len(chunks))); err != nil {
			return err
		}
	}
	return nil
}

// PageNav builds the navigation row for a paged view.
//
// Callback data is "<prefix>:prev" / "<prefix>:next" rather than an absolute
// page number, so the handler stays the single source of truth for where the
// operator currently is. An absolute number baked into a button lets a stale
// keyboard jump somewhere the operator never chose.
//
// The prefix is kept short because Telegram caps callback_data at 64 bytes.
func PageNav(prefix string, hasPrev, hasNext bool) *tb.ReplyMarkup {
	m := &tb.ReplyMarkup{}
	if !hasPrev && !hasNext {
		return m
	}

	var buttons []tb.Btn
	if hasPrev {
		buttons = append(buttons, tb.Btn{Text: "◀️", Data: prefix + ":prev", Unique: prefix + ":prev"})
	}
	if hasNext {
		buttons = append(buttons, tb.Btn{Text: "▶️", Data: prefix + ":next", Unique: prefix + ":next"})
	}
	m.Inline(m.Row(buttons...))
	return m
}

// PageHint is the "9-16 of 254" line rendered above a paged list.
func PageHint[T any](p services.Page[T]) string {
	return p.Range()
}

// callbackPageSize is the page size used when a navigation button advances a
// list whose offset is not carried in the callback data.
const callbackPageSize = services.DefaultPageSize
