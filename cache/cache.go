// Package cache coordinates cache-aside reads across processes sharing Redis.
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Cache stores JSON values of type T under one Redis key prefix.
type Cache[T any] struct {
	client  redis.UniversalClient
	prefix  string
	waiters sync.Map // lease token -> channel closed when the local subscriber wakes
}

// New creates a cache using a caller-owned Redis client.
func New[T any](client redis.UniversalClient, prefix string) (*Cache[T], error) {
	if client == nil || (reflect.ValueOf(client).Kind() == reflect.Pointer && reflect.ValueOf(client).IsNil()) {
		return nil, errors.New("cache: Redis client is required")
	}
	if prefix == "" || strings.Contains(prefix, ":") {
		return nil, errors.New("cache: prefix must be nonempty and cannot contain ':'")
	}
	return &Cache[T]{client: client, prefix: "zodiac_cache:" + prefix + ":"}, nil
}

// A lease token is never valid JSON. The loader refreshes it while running.
// If the process dies, another process can take over after at most one lease.
const (
	tokenPrefix = "!zodiac:"
	leaseTTL    = 10 * time.Second
)

// Get returns a cached value or calls load with the caller's context. ttl sets
// the value's expiration and bounds this call. If writing the loaded value
// to Redis fails, Get returns that value together with the Redis error.
func (c *Cache[T]) Get(ctx context.Context, key string, ttl time.Duration, load func(context.Context) (T, error)) (T, error) {
	var value T
	if key == "" || load == nil || ttl < time.Millisecond {
		return value, errors.New("cache: Get requires a key, a loader and a TTL of at least 1ms")
	}
	ctx, cancel := context.WithTimeout(ctx, ttl)
	defer cancel()
	key = c.prefix + key
	var token string
	for {
		raw, err := c.client.Get(ctx, key).Result()
		if ctx.Err() != nil {
			return value, ctx.Err()
		}
		if errors.Is(err, redis.Nil) {
			if token == "" {
				token = tokenPrefix + uuid.NewString()
			}
			raw, err = claim.Run(ctx, c.client, []string{key}, token, min(ttl, leaseTTL).Milliseconds()).Text()
			if err == nil && raw == token {
				return c.populate(ctx, key, token, ttl, load)
			}
		}
		if err != nil {
			return value, err
		}
		if !strings.HasPrefix(raw, tokenPrefix) {
			err = json.Unmarshal([]byte(raw), &value)
			return value, err
		}
		if err := c.wait(ctx, key, raw); err != nil {
			return value, err
		}
	}
}

var claim = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value then return value end
redis.call("SET", KEYS[1], ARGV[1], "PX", ARGV[2])
return ARGV[1]`)

// Complete or release the lease only if this loader still owns the key.
var finish = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
if #ARGV == 1 then
    redis.call("DEL", KEYS[1])
else
    redis.call("SET", KEYS[1], ARGV[2], "PX", ARGV[3])
end
redis.call("PUBLISH", KEYS[1], "")
return 1`)

var refresh = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("PEXPIRE", KEYS[1], ARGV[2])`)

func (c *Cache[T]) populate(ctx context.Context, key, token string, ttl time.Duration, load func(context.Context) (T, error)) (T, error) {
	keys := []string{key}
	heartbeat, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(leaseTTL / 2)
		defer tick.Stop()
		for {
			select {
			case <-heartbeat.Done():
				return
			case <-tick.C:
				ok, err := refresh.Run(heartbeat, c.client, keys, token, leaseTTL.Milliseconds()).Int()
				if err != nil || ok == 0 {
					return
				}
			}
		}
	}()
	completed := false
	defer func() {
		stop()
		<-done
		if !completed {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			_ = finish.Run(cleanup, c.client, keys, token).Err()
		}
	}()

	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	value, err := load(ctx)
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return zero, err
	}
	if err = finish.Run(ctx, c.client, keys, token, data, ttl.Milliseconds()).Err(); err != nil {
		return value, err
	}
	completed = true
	return value, nil
}

// wait shares a subscription among local callers waiting on the same lease.
func (c *Cache[T]) wait(ctx context.Context, key, token string) error {
	done := make(chan struct{})
	if other, exists := c.waiters.LoadOrStore(token, done); exists {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-other.(chan struct{}):
			return nil
		}
	}
	defer func() {
		c.waiters.Delete(token)
		close(done)
	}()

	sub := c.client.Subscribe(ctx, key)
	defer sub.Close()
	// Confirm the subscription before rechecking the key so a concurrent
	// publication cannot fall between the read and the subscription.
	stop := context.AfterFunc(ctx, func() { _ = sub.Close() })
	defer stop()
	if _, err := sub.Receive(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	ms, err := remaining.Run(ctx, c.client, []string{key}, token).Int64()
	if err != nil || ms <= 0 {
		return err
	}
	// A dead owner cannot publish. Retry when its last lease can have expired.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-sub.Channel():
	case <-time.After(time.Duration(ms) * time.Millisecond):
	}
	return nil
}

var remaining = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("PTTL", KEYS[1])`)

var invalidate = redis.NewScript(`
local n = redis.call("DEL", KEYS[1])
if n ~= 0 then redis.call("PUBLISH", KEYS[1], "") end
return n`)

// Delete invalidates the value or in-flight lease and wakes waiting callers.
func (c *Cache[T]) Delete(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("cache: key is required")
	}
	return invalidate.Run(ctx, c.client, []string{c.prefix + key}).Err()
}
