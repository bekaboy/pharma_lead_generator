package services

import (
	"context"
	"strings"
	"testing"
)

type fakeChannelSender struct {
	cards   []ChannelCard
	chats   []int64
	threads []int64
}

func (f *fakeChannelSender) SendChannelPost(context.Context, int64, string) (int, error) {
	return 1, nil
}

func (f *fakeChannelSender) SendChannelCard(_ context.Context, chatID int64, card ChannelCard, threadID int64) (int, error) {
	f.cards = append(f.cards, card)
	f.chats = append(f.chats, chatID)
	f.threads = append(f.threads, threadID)
	return len(f.chats), nil
}

func (f *fakeChannelSender) ChannelTitle(context.Context, int64) (string, error) {
	return "Test Chat", nil
}

type fakeChannelRecord struct {
	target  ChannelTarget
	batchID string
	thread  int64
	body    string
	message int
}

type fakeChannelLedger struct {
	records []fakeChannelRecord
}

func (f *fakeChannelLedger) SaveChannelPostRecord(_ context.Context, target ChannelTarget,
	_ []string, body, batchID string, threadID int64, telegramMessageID int, _ int64) (string, error) {
	f.records = append(f.records, fakeChannelRecord{
		target: target, batchID: batchID, thread: threadID, body: body, message: telegramMessageID,
	})
	return "record-1", nil
}

func TestNormaliseChannelChatType(t *testing.T) {
	for _, raw := range []string{"channel", "Channel", "group", "supergroup", " super group "} {
		if _, err := NormaliseChannelChatType(raw); err != nil {
			t.Errorf("NormaliseChannelChatType(%q): %v", raw, err)
		}
	}
	if _, err := NormaliseChannelChatType("private"); err == nil {
		t.Fatal("private chats must not be post targets")
	}
	if !SupportedChannelChatType("supergroup") {
		t.Fatal("supergroup must be supported")
	}
	if got := ChannelChatTypeLabel("group"); got != "Group" {
		t.Fatalf("label = %q", got)
	}
}

func TestNewChannelBatchIDLooksLikeUUID(t *testing.T) {
	id, err := NewChannelBatchID()
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(id, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 || len(parts[2]) != 4 || len(parts[3]) != 4 || len(parts[4]) != 12 {
		t.Fatalf("batch id %q is not UUID-shaped", id)
	}
}

func TestPostCardSharesOneBatchAcrossTargets(t *testing.T) {
	sender := &fakeChannelSender{}
	ledger := &fakeChannelLedger{}
	poster := NewChannelPoster(ledger, sender)
	card := ChannelCard{Text: "hello", Caption: "hello"}
	targets := []ChannelTarget{
		{ChatID: -1001, ChatType: ChannelChatChannel, Title: "Channel", MessageThreadID: 0},
		{ChatID: -1002, ChatType: ChannelChatGroup, Title: "Group", MessageThreadID: 77},
	}
	for _, target := range targets {
		if _, _, err := poster.PostCard(context.Background(), target, []string{"p1"}, card, "batch-1", 9); err != nil {
			t.Fatalf("post to %d: %v", target.ChatID, err)
		}
	}
	if len(sender.cards) != 2 || len(ledger.records) != 2 {
		t.Fatalf("sent %d, recorded %d", len(sender.cards), len(ledger.records))
	}
	if sender.threads[1] != 77 {
		t.Fatalf("thread = %d, want 77", sender.threads[1])
	}
	for _, record := range ledger.records {
		if record.batchID != "batch-1" {
			t.Fatalf("batch = %q", record.batchID)
		}
	}
}

func TestChannelURLMarkupRejectsNonWebLinks(t *testing.T) {
	markup := channelURLMarkup([]ChannelURLButton{
		{Text: "Visit", URL: "https://example.com"},
		{Text: "Bad", URL: "javascript:alert(1)"},
		{Text: "", URL: "https://example.org"},
	})
	if markup == nil {
		t.Fatal("expected a markup with the valid link")
	}
	if len(markup.InlineKeyboard) != 1 || len(markup.InlineKeyboard[0]) != 1 {
		t.Fatalf("markup rows = %#v", markup.InlineKeyboard)
	}
	if markup.InlineKeyboard[0][0].URL != "https://example.com" {
		t.Fatalf("button = %#v", markup.InlineKeyboard[0][0])
	}
}
