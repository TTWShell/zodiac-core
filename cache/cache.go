// Package cache coordinates cache-aside reads across processes sharing Redis.
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"math/rand/v2"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Control values start with '!', which is never valid JSON.
const (
	controlPrefix  = "!zodiac:"
	leasePrefix    = controlPrefix + "lease:"
	notFoundMarker = controlPrefix + "missing"
)

// Cache stores JSON values of type T under one Redis key prefix.
// T must round-trip through encoding/json. Each Get decodes its own copy.
type Cache[T any] struct {
	client  redis.UniversalClient
	prefix  string
	opts    options
	flights flightGroup
}

// Loader fetches a value from the origin. Use the supplied context for all
// downstream calls. A loader can outlive the request that started it if
// other callers are still waiting for the same key.
type Loader[T any] = func(context.Context) (T, error)

// Option configures a [Cache].
type Option func(*options) error

type options struct {
	loadTimeout time.Duration
	leaseTTL    time.Duration
	ttlJitter   float64
	notFoundErr error
	notFoundTTL time.Duration
	logger      *slog.Logger
}

// WithLoadTimeout limits one shared call to the loader, including JSON encoding.
// The default is 30s. The timeout is independent of caller deadlines and cache TTLs.
func WithLoadTimeout(d time.Duration) Option {
	return func(o *options) error {
		if d <= 0 {
			return errors.New("cache: load timeout must be positive")
		}
		o.loadTimeout = d
		return nil
	}
}

// WithLeaseTTL sets how long a single-loader Redis lease remains valid without
// heartbeat renewal. Default is 5s.
func WithLeaseTTL(d time.Duration) Option {
	return func(o *options) error {
		if d < 3*time.Millisecond {
			return errors.New("cache: lease TTL must be at least 3ms")
		}
		o.leaseTTL = d
		return nil
	}
}

// WithTTLJitter sets the fractional downward jitter applied to cached entry
// TTLs to avoid synchronized expirations. ratio must be in [0, 1). Default is 0.1.
func WithTTLJitter(ratio float64) Option {
	return func(o *options) error {
		if math.IsNaN(ratio) || ratio < 0 || ratio >= 1 {
			return errors.New("cache: TTL jitter must be in [0, 1)")
		}
		o.ttlJitter = ratio
		return nil
	}
}

// WithNotFound caches a negative marker for ttl when the loader returns an
// error matching target via [errors.Is]. Subsequent reads return target until
// ttl expires or [Cache.Delete] invalidates the key.
func WithNotFound(target error, ttl time.Duration) Option {
	return func(o *options) error {
		if target == nil || ttl < time.Millisecond {
			return errors.New("cache: WithNotFound requires a non-nil error and a TTL of at least 1ms")
		}
		o.notFoundErr = target
		o.notFoundTTL = ttl
		return nil
	}
}

// WithLogger configures a logger for non-fatal cache degradation events such as
// Redis write failures, corrupted cached entries, or lease cleanup errors.
func WithLogger(logger *slog.Logger) Option {
	return func(o *options) error {
		o.logger = logger
		return nil
	}
}

// New creates a cache using a caller-owned Redis client. Reads must go to
// the primary so a successful Delete is visible to subsequent readers.
func New[T any](client redis.UniversalClient, prefix string, opts ...Option) (*Cache[T], error) {
	v := reflect.ValueOf(client)
	if client == nil || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return nil, errors.New("cache: Redis client is required")
	}
	if cluster, ok := client.(*redis.ClusterClient); ok && cluster.Options().ReadOnly {
		return nil, errors.New("cache: Redis Cluster requires primary reads")
	}
	if prefix == "" || strings.Contains(prefix, ":") {
		return nil, errors.New("cache: prefix must be nonempty and cannot contain ':'")
	}
	cfg := options{leaseTTL: 5 * time.Second, loadTimeout: 30 * time.Second, ttlJitter: 0.1}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&cfg); err != nil {
			return nil, err
		}
	}
	return &Cache[T]{
		client: client,
		prefix: "zodiac_cache:" + prefix + ":",
		opts:   cfg,
	}, nil
}

// Get returns the cached value or loads it under a renewable lease. Use
// equivalent loaders for the same key. ttl controls only the cached value.
// Each caller may cancel independently. The loader receives a shared context
// canceled when all local waiters leave or [WithLoadTimeout] expires.
//
// Redis read errors reach the caller. If writing the result fails, Get
// returns the loaded value and logs the failure when [WithLogger] is set.
func (c *Cache[T]) Get(ctx context.Context, key string, ttl time.Duration, load Loader[T]) (T, error) {
	var zero T
	if key == "" || load == nil || ttl < time.Millisecond {
		return zero, errors.New("cache: Get requires a key, a loader and a TTL of at least 1ms")
	}
	fullKey := c.prefix + key
	for attempt := 0; ; attempt++ {
		raw, err := c.readOrLoad(ctx, fullKey, ttl, load)
		if err != nil {
			return zero, err
		}
		if raw == notFoundMarker && c.opts.notFoundErr != nil {
			return zero, c.opts.notFoundErr
		}
		var value T
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			if attempt > 0 {
				return zero, err
			}
			c.logWarn(ctx, "cache: deleting corrupted entry", "key", fullKey, "error", err)
			if err := c.removeIfEqual(ctx, fullKey, raw); err != nil {
				return zero, err
			}
			continue
		}
		return value, nil
	}
}

// Delete removes the value or lease. Readers that observed the old lease may
// finish, but cannot overwrite a newer value or serve subsequent requests.
func (c *Cache[T]) Delete(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("cache: key is required")
	}
	return c.client.Del(ctx, c.prefix+key).Err()
}

// Both fields are part of the identity. A token is valid for just one key.
type lease struct {
	key   string
	token string
}

var claim = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value then return value end
redis.call("SET", KEYS[1], ARGV[1], "PX", ARGV[2])
return ARGV[1]`)

var refresh = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("PEXPIRE", KEYS[1], ARGV[2])`)

var store = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
redis.call("SET", KEYS[1], ARGV[2], "PX", ARGV[3])
return 1`)

var remove = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("DEL", KEYS[1])`)

// Check and remove a persistent lease atomically. A valid lease always
// expires, even if its owner disappeared without releasing it.
var poll = redis.NewScript(`
local value = redis.call("GET", KEYS[1])
if value == ARGV[1] and redis.call("PTTL", KEYS[1]) == -1 then
    redis.call("DEL", KEYS[1])
    return false
end
return value`)

// Keep a Redis miss distinct from an error returned by the loader, which
// may itself be redis.Nil.
var errMiss = errors.New("cache: missing Redis key")

func redisEntry(raw string, err error) (string, error) {
	if errors.Is(err, redis.Nil) {
		return "", errMiss
	}
	return raw, err
}

func (c *Cache[T]) readOrLoad(ctx context.Context, key string, ttl time.Duration, load Loader[T]) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Always observe Redis before joining a local load. A different replica
	// may have deleted the previous lease even while its loader is running.
	raw, err := redisEntry(c.client.Get(redis.WithoutCache(ctx), key).Result())
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		switch {
		case err == errMiss:
			// Register before claiming so a caller seeing our token can
			// immediately join this load, even before the claim reply arrives.
			id := lease{key: key, token: leasePrefix + uuid.NewString()}
			raw, err = c.flights.do(ctx, id, func(shared context.Context) (string, error) {
				return c.claimAndLoad(shared, id, ttl, load)
			})
		case err != nil:
			return "", err
		case strings.HasPrefix(raw, leasePrefix):
			id := lease{key: key, token: raw}
			raw, err = c.flights.do(ctx, id, func(shared context.Context) (string, error) {
				return c.waitForChange(shared, id)
			})
		default:
			return raw, nil
		}
	}
}

func (c *Cache[T]) claimAndLoad(ctx context.Context, id lease, ttl time.Duration, load Loader[T]) (string, error) {
	keys := []string{id.key}
	current, err := claim.Run(ctx, c.client, keys, id.token, c.opts.leaseTTL.Milliseconds()).Text()
	if err != nil {
		// The server may have installed our token before the reply was lost.
		c.release(ctx, id)
		return "", err
	}
	if current != id.token {
		return current, nil
	}

	completed := false
	defer func() {
		if !completed {
			c.release(ctx, id)
		}
	}()
	raw, err := c.loadWithHeartbeat(ctx, id, load)
	if err != nil {
		return "", err
	}
	if raw == notFoundMarker {
		ttl = c.opts.notFoundTTL
	}
	written, err := store.Run(ctx, c.client, keys, id.token, raw, c.opts.expireMillis(ttl)).Int()
	if err != nil {
		c.logWarn(ctx, "cache: failed to write entry", "key", id.key, "error", err)
		return raw, nil
	}
	// A concurrent Delete or a new owner superseded us. Only callers that
	// already observed this token may receive the original query result.
	completed = true
	if written == 0 && c.opts.logger != nil {
		c.opts.logger.DebugContext(ctx, "cache: lease superseded", "key", id.key)
	}
	return raw, nil
}

// Only the coordinator touches Redis. Even a loader that ignores cancellation
// cannot keep renewing the lease or publish a late result.
func (c *Cache[T]) loadWithHeartbeat(ctx context.Context, id lease, load Loader[T]) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.loadTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	go c.renew(ctx, id)
	loaded := make(chan result, 1)
	go func() {
		loaded <- invoke(ctx, func(ctx context.Context) (string, error) {
			return c.loadEntry(ctx, load)
		})
	}()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-loaded:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return r.unpack()
	}
}

func (c *Cache[T]) loadEntry(ctx context.Context, load Loader[T]) (string, error) {
	value, err := load(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if c.opts.notFoundErr != nil && errors.Is(err, c.opts.notFoundErr) {
			return notFoundMarker, nil
		}
		return "", err
	}
	data, err := json.Marshal(value)
	return string(data), err
}

// Run independently so a slow refresh cannot delay the loader's result.
// A late refresh can only extend its own token, never the stored value.
func (c *Cache[T]) renew(ctx context.Context, id lease) {
	tick := time.NewTicker(c.opts.leaseTTL / 3)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			ok, err := refresh.Run(ctx, c.client, []string{id.key}, id.token, c.opts.leaseTTL.Milliseconds()).Int()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				c.logWarn(ctx, "cache: lease refresh failed", "key", id.key, "error", err)
				continue
			}
			if ok == 0 {
				return
			}
		}
	}
}

// Return the new state to Get, which coordinates the next lease separately.
func (c *Cache[T]) waitForChange(ctx context.Context, id lease) (string, error) {
	const maxBackoff = 100 * time.Millisecond
	for backoff := 5 * time.Millisecond; ; backoff = min(backoff*2, maxBackoff) {
		delay := backoff - backoff/4 + rand.N(backoff/2)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delay):
		}
		raw, err := poll.Run(ctx, c.client, []string{id.key}, id.token).Text()
		if err != nil || raw != id.token {
			return redisEntry(raw, err)
		}
	}
}

func (c *Cache[T]) release(ctx context.Context, id lease) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), min(time.Second, c.opts.leaseTTL))
	defer cancel()
	if err := c.removeIfEqual(cleanup, id.key, id.token); err != nil {
		c.logWarn(ctx, "cache: failed to release lease", "key", id.key, "error", err)
	}
}

func (c *Cache[T]) removeIfEqual(ctx context.Context, key, expected string) error {
	return remove.Run(ctx, c.client, []string{key}, expected).Err()
}

// Redis PX takes whole milliseconds. Rounding a jittered duration down
// afterward can turn a 10% reduction on a 2ms TTL into a 50% reduction.
func (o options) expireMillis(ttl time.Duration) int64 {
	ms := ttl.Milliseconds()
	reduction := int64(float64(ms) * o.ttlJitter)
	if reduction == 0 {
		return ms
	}
	return ms - rand.Int64N(reduction+1)
}

func (c *Cache[T]) logWarn(ctx context.Context, msg string, args ...any) {
	if c.opts.logger != nil {
		c.opts.logger.WarnContext(ctx, msg, args...)
	}
}
