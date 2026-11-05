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

	// Active context is kept separate from the FSM: the FSM drives multi-step
	// text flows, and a stale flow state must not make a bare photo upload
	// ambiguous about which product it belongs to.
	GetActiveContext(ctx context.Context, userID int64) (map[string]string, error)
	SetActiveContext(ctx context.Context, userID int64, data map[string]string) error
	ClearActiveContext(ctx context.Context, userID int64) error
}

type memoryStore struct {
	mu     sync.RWMutex
	items  map[int64]*services.FSMState
	active map[int64]activeEntry
}

// activeEntry is an in-memory active context. The Redis implementation expires
// these; the memory fallback has no sweeper, so it carries its own expiry rather
// than growing without bound -- this is the degraded mode that runs precisely
// when something is already wrong, so an unbounded map is the last thing it
// should add.
type activeEntry struct {
	data      map[string]string
	expiresAt time.Time
}

// activeTTL matches services.activeTTL.
const activeTTL = 15 * time.Minute

func newMemoryStore() *memoryStore {
	return &memoryStore{
		items:  make(map[int64]*services.FSMState),
		active: make(map[int64]activeEntry),
	}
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

// GetActiveContext returns the last-viewed entity, or nil when there is none or
// the entry has expired.
func (m *memoryStore) GetActiveContext(_ context.Context, userID int64) (map[string]string, error) {
	m.mu.RLock()
	entry, ok := m.active[userID]
	m.mu.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, nil
	}
	clone := make(map[string]string, len(entry.data))
	for k, v := range entry.data {
		clone[k] = v
	}
	return clone, nil
}

// SetActiveContext records the last-viewed entity.
func (m *memoryStore) SetActiveContext(_ context.Context, userID int64, data map[string]string) error {
	clone := make(map[string]string, len(data))
	for k, v := range data {
		clone[k] = v
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active[userID] = activeEntry{data: clone, expiresAt: time.Now().Add(activeTTL)}
	return nil
}

// ClearActiveContext forgets the last-viewed entity.
func (m *memoryStore) ClearActiveContext(_ context.Context, userID int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.active, userID)
	return nil
}

// NewMemoryStore returns an in-process state backend. Exported so callers can
// explicitly opt into degraded mode.
func NewMemoryStore() Store { return newMemoryStore() }
