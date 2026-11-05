package services

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type UpstashClient struct {
	client *redis.Client
}

func NewUpstashClient(redisURL string) (*UpstashClient, error) {
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	opt.MaxRetries = 3
	opt.MinRetryBackoff = 100 * time.Millisecond
	opt.MaxRetryBackoff = 1 * time.Second
	opt.DialTimeout = 5 * time.Second
	opt.ReadTimeout = 3 * time.Second
	opt.WriteTimeout = 3 * time.Second
	opt.PoolSize = 10
	opt.MinIdleConns = 2

	client := redis.NewClient(opt)
	if err := client.Ping(context.Background()).Err(); err != nil {
		return nil, fmt.Errorf("ping: %w", err)
	}

	return &UpstashClient{client: client}, nil
}

func (c *UpstashClient) Close() error {
	return c.client.Close()
}

func (c *UpstashClient) Client() *redis.Client {
	return c.client
}

// ===================== FSM (Finite State Machine) =====================

type FSMState struct {
	UserID    int64             `json:"user_id"`
	State     string            `json:"state"`
	Data      map[string]string `json:"data"`
	Step      int               `json:"step"`
	UpdatedAt time.Time         `json:"updated_at"`
}

const fsmTTL = 30 * time.Minute

func (c *UpstashClient) GetFSM(ctx context.Context, userID int64) (*FSMState, error) {
	key := fmt.Sprintf("fsm:%d", userID)
	data, err := c.client.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var fsm FSMState
	if err := json.Unmarshal(data, &fsm); err != nil {
		return nil, err
	}
	return &fsm, nil
}

func (c *UpstashClient) SetFSM(ctx context.Context, fsm *FSMState) error {
	key := fmt.Sprintf("fsm:%d", fsm.UserID)
	fsm.UpdatedAt = time.Now()
	data, err := json.Marshal(fsm)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, key, data, fsmTTL).Err()
}

func (c *UpstashClient) DeleteFSM(ctx context.Context, userID int64) error {
	key := fmt.Sprintf("fsm:%d", userID)
	return c.client.Del(ctx, key).Err()
}

func (c *UpstashClient) ClearFSM(ctx context.Context, userID int64) error {
	return c.DeleteFSM(ctx, userID)
}

// ===================== Rate Limiting =====================

func (c *UpstashClient) CheckRateLimit(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	rlKey := fmt.Sprintf("ratelimit:%s", key)
	count, err := c.client.Incr(ctx, rlKey).Result()
	if err != nil {
		return false, err
	}

	if count == 1 {
		c.client.Expire(ctx, rlKey, window)
	}

	return count <= int64(limit), nil
}

// ===================== Session / Cache =====================

func (c *UpstashClient) SetCache(ctx context.Context, key string, value any, ttl time.Duration) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, key, data, ttl).Err()
}

func (c *UpstashClient) GetCache(ctx context.Context, key string, dest any) error {
	data, err := c.client.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
}

func (c *UpstashClient) DeleteCache(ctx context.Context, key string) error {
	return c.client.Del(ctx, key).Err()
}

// ===================== Webhook Tracking =====================

func (c *UpstashClient) SetWebhookPending(ctx context.Context, updateID int, timeout time.Duration) error {
	key := fmt.Sprintf("webhook:%d", updateID)
	return c.client.Set(ctx, key, "pending", timeout).Err()
}

func (c *UpstashClient) IsWebhookProcessed(ctx context.Context, updateID int) (bool, error) {
	key := fmt.Sprintf("webhook:%d", updateID)
	exists, err := c.client.Exists(ctx, key).Result()
	return exists == 0, err // true if NOT exists (processed)
}

func (c *UpstashClient) MarkWebhookProcessed(ctx context.Context, updateID int) error {
	key := fmt.Sprintf("webhook:%d", updateID)
	return c.client.Del(ctx, key).Err()
}

// ===================== Active entity context =====================

// ActiveContext remembers which organisation or product the operator was last
// looking at.
//
// It is deliberately separate from the FSM: the FSM drives multi-step text flows
// and a stale flow state must not make a bare photo upload ambiguous.
// A short TTL matches the FSM's, and clearing it on a flow change is not needed
// because it is only ever read by an upload.

// activeTTL is shorter than the FSM's 30 minutes: the context only needs to
// survive the seconds between opening a product and attaching its photo.
const activeTTL = 15 * time.Minute

// GetActiveContext returns the last-viewed entity, or nil when there is none.
func (c *UpstashClient) GetActiveContext(ctx context.Context, userID int64) (map[string]string, error) {
	key := fmt.Sprintf("active:%d", userID)
	data, err := c.client.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]string
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetActiveContext records the last-viewed entity.
func (c *UpstashClient) SetActiveContext(ctx context.Context, userID int64, data map[string]string) error {
	key := fmt.Sprintf("active:%d", userID)
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return c.client.Set(ctx, key, encoded, activeTTL).Err()
}

// ClearActiveContext forgets the last-viewed entity.
func (c *UpstashClient) ClearActiveContext(ctx context.Context, userID int64) error {
	return c.client.Del(ctx, fmt.Sprintf("active:%d", userID)).Err()
}
