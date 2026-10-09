package fsm

import (
	"context"
	"sync"
	"time"

	"github.com/httpsms/telegram-bot/internal/services"
)

// Store is the persistence backend for conversation state. It exists so the
// bot can run without Redis rather than refusing to start: a misconfigured or
// unreachable REDIS_URL must not take the whole bot offline.
type Store interface {
	GetFSM(ctx context.Context, userID int64) (*services.FSMState, error)
	SetFSM(ctx context.Context, fsm *services.FSMState) error
	ClearFSM(ctx context.Context, userID int64) error
}

type memoryStore struct {
	mu    sync.RWMutex
	items map[int64]*services.FSMState
}

func newMemoryStore() *memoryStore {
	return &memoryStore{items: make(map[int64]*services.FSMState)}
}

func (m *memoryStore) GetFSM(_ context.Context, userID int64) (*services.FSMState, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	fsm, ok := m.items[userID]
	if !ok {
		return nil, nil
	}
	clone := *fsm
	if fsm.Data != nil {
		clone.Data = make(map[string]string, len(fsm.Data))
		for k, v := range fsm.Data {
			clone.Data[k] = v
		}
	}
	return &clone, nil
}

func (m *memoryStore) SetFSM(_ context.Context, fsm *services.FSMState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fsm.UpdatedAt = time.Now()
	clone := *fsm
	if fsm.Data != nil {
		clone.Data = make(map[string]string, len(fsm.Data))
		for k, v := range fsm.Data {
			clone.Data[k] = v
		}
	}
	m.items[fsm.UserID] = &clone
	return nil
}

func (m *memoryStore) ClearFSM(_ context.Context, userID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, userID)
	return nil
}

// NewMemoryStore returns an in-process state backend. Exported so callers can
// explicitly opt into degraded mode.
func NewMemoryStore() Store { return newMemoryStore() }
