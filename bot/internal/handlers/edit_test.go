package handlers

import (
	"errors"
	"strings"
	"testing"

	tb "gopkg.in/telebot.v4"
)

type fakeEditContext struct {
	tb.Context
	callback *tb.Callback
	sends    []interface{}
	edits    []interface{}
	editOpts [][]interface{}
	sendOpts [][]interface{}
	editErr  error
	sendErr  error
}

func (f *fakeEditContext) Callback() *tb.Callback {
	return f.callback
}

func (f *fakeEditContext) Send(what interface{}, opts ...interface{}) error {
	f.sends = append(f.sends, what)
	f.sendOpts = append(f.sendOpts, opts)
	return f.sendErr
}

func (f *fakeEditContext) Edit(what interface{}, opts ...interface{}) error {
	f.edits = append(f.edits, what)
	f.editOpts = append(f.editOpts, opts)
	return f.editErr
}

func TestEditAwareContextEditsFirstString(t *testing.T) {
	fake := &fakeEditContext{callback: &tb.Callback{}}
	c := &editAwareContext{Context: fake}

	if err := c.Send("hello", tb.ModeMarkdown); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(fake.edits) != 1 || fake.edits[0] != "hello" {
		t.Fatalf("edits = %#v, want one string edit", fake.edits)
	}
	if len(fake.sends) != 0 {
		t.Fatalf("sends = %#v, want none", fake.sends)
	}
	if !hasMarkup(fake.editOpts[0]) {
		t.Error("edit did not carry a reply markup")
	}
}

func TestEditAwareContextSendsLaterPayloads(t *testing.T) {
	fake := &fakeEditContext{callback: &tb.Callback{}}
	c := &editAwareContext{Context: fake}

	if err := c.Send("first"); err != nil {
		t.Fatal(err)
	}
	if err := c.Send("second"); err != nil {
		t.Fatal(err)
	}
	if len(fake.edits) != 1 {
		t.Errorf("edits = %d, want 1", len(fake.edits))
	}
	if len(fake.sends) != 1 || fake.sends[0] != "second" {
		t.Errorf("sends = %#v, want the second payload", fake.sends)
	}
}

func TestEditAwareContextSendsMediaWithoutEditing(t *testing.T) {
	fake := &fakeEditContext{callback: &tb.Callback{}}
	c := &editAwareContext{Context: fake}

	photo := &tb.Photo{File: tb.File{FileID: "photo"}}
	if err := c.Send(photo); err != nil {
		t.Fatal(err)
	}
	if len(fake.edits) != 0 {
		t.Errorf("media was edited: %#v", fake.edits)
	}
	if len(fake.sends) != 1 {
		t.Errorf("sends = %d, want 1", len(fake.sends))
	}

	if err := c.Send("caption"); err != nil {
		t.Fatal(err)
	}
	if len(fake.edits) != 0 {
		t.Errorf("a string after media was edited: %#v", fake.edits)
	}
	if len(fake.sends) != 2 {
		t.Errorf("sends = %d, want 2", len(fake.sends))
	}
}

func TestEditAwareContextIgnoresNotModified(t *testing.T) {
	for _, err := range []error{
		tb.ErrMessageNotModified,
		tb.ErrSameMessageContent,
		errors.New("Bad Request: message is not modified"),
	} {
		t.Run(err.Error(), func(t *testing.T) {
			fake := &fakeEditContext{callback: &tb.Callback{}, editErr: err}
			c := &editAwareContext{Context: fake}

			if got := c.Send("same"); got != nil {
				t.Fatalf("Send returned %v, want nil", got)
			}
			if len(fake.sends) != 0 {
				t.Errorf("sends = %#v, want none", fake.sends)
			}
		})
	}
}

func TestEditAwareContextFallsBackForOldMessages(t *testing.T) {
	for _, err := range []error{
		tb.ErrCantEditMessage,
		tb.ErrTooLongMessage,
		errors.New("Bad Request: message is too old"),
		errors.New("Bad Request: message to edit not found"),
	} {
		t.Run(err.Error(), func(t *testing.T) {
			fake := &fakeEditContext{callback: &tb.Callback{}, editErr: err}
			c := &editAwareContext{Context: fake}

			if got := c.Send("fallback"); got != nil {
				t.Fatalf("Send returned %v, want nil", got)
			}
			if len(fake.sends) != 1 || fake.sends[0] != "fallback" {
				t.Errorf("sends = %#v, want one fallback send", fake.sends)
			}
			if !hasMarkup(fake.sendOpts[0]) {
				t.Error("fallback send did not carry a reply markup")
			}
		})
	}
}

func TestEditAwareContextReturnsUnknownError(t *testing.T) {
	want := errors.New("network down")
	fake := &fakeEditContext{callback: &tb.Callback{}, editErr: want}
	c := &editAwareContext{Context: fake}

	if got := c.Send("hello"); !errors.Is(got, want) {
		t.Fatalf("Send = %v, want %v", got, want)
	}
	if len(fake.sends) != 0 {
		t.Errorf("sends = %#v, want none", fake.sends)
	}
}

func TestEditAwareContextSendsWithoutCallback(t *testing.T) {
	fake := &fakeEditContext{}
	c := &editAwareContext{Context: fake}

	if err := c.Send("hello"); err != nil {
		t.Fatal(err)
	}
	if len(fake.edits) != 0 {
		t.Errorf("edits = %#v, want none", fake.edits)
	}
	if len(fake.sends) != 1 {
		t.Errorf("sends = %d, want 1", len(fake.sends))
	}
}

func TestEditAwareContextReplacesNilMarkup(t *testing.T) {
	fake := &fakeEditContext{callback: &tb.Callback{}}
	c := &editAwareContext{Context: fake}

	if err := c.Send("hello", (*tb.ReplyMarkup)(nil)); err != nil {
		t.Fatal(err)
	}
	if !hasMarkup(fake.editOpts[0]) {
		t.Error("nil markup was not replaced")
	}
}

func TestEditAwareContextChunkedEditsFirstChunk(t *testing.T) {
	fake := &fakeEditContext{callback: &tb.Callback{}}
	c := &editAwareContext{Context: fake}
	text := strings.Repeat("x", telegramMessageLimit+10)

	if err := SendChunked(c, text); err != nil {
		t.Fatal(err)
	}
	if len(fake.edits) != 1 {
		t.Errorf("edits = %d, want 1", len(fake.edits))
	}
	if len(fake.sends) != 1 {
		t.Errorf("sends = %d, want 1", len(fake.sends))
	}
}

func hasMarkup(opts []interface{}) bool {
	for _, opt := range opts {
		if markup, ok := opt.(*tb.ReplyMarkup); ok && markup != nil {
			return true
		}
	}
	return false
}
