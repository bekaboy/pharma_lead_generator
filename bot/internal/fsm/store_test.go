package fsm

import (
	"context"
	"testing"

	"github.com/httpsms/telegram-bot/internal/services"
)

func TestMemoryStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()

	if got, err := s.GetFSM(ctx, 42); err != nil || got != nil {
		t.Fatalf("empty store should return nil,nil; got %v,%v", got, err)
	}

	if err := s.SetFSM(ctx, &services.FSMState{
		UserID: 42, State: StateComposeCampaign,
		Data: map[string]string{"body": "hello"}, Step: 2,
	}); err != nil {
		t.Fatalf("SetFSM: %v", err)
	}

	got, err := s.GetFSM(ctx, 42)
	if err != nil || got == nil {
		t.Fatalf("GetFSM after set: %v,%v", got, err)
	}
	if got.State != StateComposeCampaign || got.Step != 2 || got.Data["body"] != "hello" {
		t.Fatalf("unexpected round-trip result: %+v", got)
	}

	// Mutating the returned copy must not corrupt stored state.
	got.Data["body"] = "tampered"
	again, _ := s.GetFSM(ctx, 42)
	if again.Data["body"] != "hello" {
		t.Fatalf("stored state was mutated through the returned copy: %q", again.Data["body"])
	}

	// Per-user isolation.
	if err := s.SetFSM(ctx, &services.FSMState{UserID: 99, State: StateIdle}); err != nil {
		t.Fatalf("SetFSM second user: %v", err)
	}
	if other, _ := s.GetFSM(ctx, 99); other == nil || other.State != StateIdle {
		t.Fatalf("second user state missing or wrong: %+v", other)
	}

	if err := s.ClearFSM(ctx, 42); err != nil {
		t.Fatalf("ClearFSM: %v", err)
	}
	if got, _ := s.GetFSM(ctx, 42); got != nil {
		t.Fatalf("state should be gone after clear, got %+v", got)
	}
	if other, _ := s.GetFSM(ctx, 99); other == nil {
		t.Fatal("clearing one user wiped another")
	}
}
