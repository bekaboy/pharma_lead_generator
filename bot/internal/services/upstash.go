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

// ===================== SMS Queue =====================

type SMSMessage struct {
	To       string `json:"to"`
	Content  string `json:"content"`
	Campaign string `json:"campaign_id,omitempty"`
	Retries  int    `json:"retries"`
}

const smsQueueKey = "queue:sms"

func (c *UpstashClient) EnqueueSMS(ctx context.Context, msg *SMSMessage) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return c.client.LPush(ctx, smsQueueKey, data).Err()
}

func (c *UpstashClient) DequeueSMS(ctx context.Context) (*SMSMessage, error) {
	data, err := c.client.RPop(ctx, smsQueueKey).Bytes()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var msg SMSMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

func (c *UpstashClient) QueueLength(ctx context.Context) (int64, error) {
	return c.client.LLen(ctx, smsQueueKey).Result()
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
