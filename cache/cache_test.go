package cache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type testUser struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func newRedisClient(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("ZODIAC_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set ZODIAC_TEST_REDIS_URL to run the Redis tests")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(opts)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func newTestCache(t *testing.T, prefix string, opts ...Option) (*Cache[string], *redis.Client) {
	t.Helper()
	client := newRedisClient(t)
	c, err := New[string](client, prefix, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c, client
}

func newReplica(t *testing.T, prefix string, opts ...Option) *Cache[string] {
	t.Helper()
	c, _ := newTestCache(t, prefix, opts...)
	return c
}

func unexpectedLoad(context.Context) (string, error) {
	return "", errors.New("unexpected load")
}

// afterScript injects a failure or delay after Redis has executed a script.
type afterScript func(*redis.Cmd) error

func (h afterScript) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h afterScript) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h afterScript) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if err := next(ctx, cmd); err != nil {
			return err
		}
		if script, ok := cmd.(*redis.Cmd); ok && (cmd.Name() == "evalsha" || cmd.Name() == "eval") {
			return h(script)
		}
		return nil
	}
}

func TestCache(t *testing.T) {
	prefix := uuid.NewString()
	owner, server := newTestCache(t, prefix)
	peer := newReplica(t, prefix)

	t.Run("loader panic releases lease", func(t *testing.T) {
		// The retry must succeed before the five-second lease can expire.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		func() {
			defer func() {
				if recover() != "broken" {
					t.Error("expected loader panic")
				}
			}()
			_, _ = owner.Get(ctx, "panic", time.Minute, func(context.Context) (string, error) { panic("broken") })
		}()
		got, err := peer.Get(ctx, "panic", time.Minute, func(context.Context) (string, error) { return "ok", nil })
		if err != nil || got != "ok" {
			t.Fatalf("retry: %q, %v", got, err)
		}
	})

	t.Run("typed nil is a cached JSON null", func(t *testing.T) {
		c, err := New[*int](server, prefix)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for range 2 {
			v, err := c.Get(t.Context(), "nil", time.Minute, func(context.Context) (*int, error) {
				calls++
				return nil, nil
			})
			if v != nil || err != nil {
				t.Fatalf("got %v, %v", v, err)
			}
		}
		if calls != 1 {
			t.Fatalf("loads = %d", calls)
		}
	})

	t.Run("WithNotFound caches missing sentinel and clears on delete", func(t *testing.T) {
		errNotFound := errors.New("record not found")
		const missingTTL = 10 * time.Second
		opts := []Option{WithNotFound(errNotFound, missingTTL), WithTTLJitter(0)}
		c1, err := New[testUser](server, prefix, opts...)
		if err != nil {
			t.Fatal(err)
		}
		c2, err := New[testUser](newRedisClient(t), prefix, opts...)
		if err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		for range 2 {
			_, err := c1.Get(t.Context(), "missing-user", time.Minute, func(context.Context) (testUser, error) {
				calls.Add(1)
				return testUser{}, errNotFound
			})
			if !errors.Is(err, errNotFound) {
				t.Fatalf("got %v, want %v", err, errNotFound)
			}
		}
		remaining, err := server.PTTL(t.Context(), "zodiac_cache:"+prefix+":missing-user").Result()
		if err != nil || remaining < missingTTL-time.Second || remaining > missingTTL {
			t.Fatalf("negative TTL = %v, %v; want close to %v", remaining, err, missingTTL)
		}
		// Another replica also sees the cached negative marker without hitting the loader.
		_, err = c2.Get(t.Context(), "missing-user", time.Minute, func(context.Context) (testUser, error) {
			calls.Add(1)
			return testUser{}, errors.New("unexpected load")
		})
		if !errors.Is(err, errNotFound) {
			t.Fatalf("peer got %v, want %v", err, errNotFound)
		}
		if calls.Load() != 1 {
			t.Fatalf("loads = %d, want 1", calls.Load())
		}

		// Delete clears the negative marker so the newly created record can be loaded.
		if err := c1.Delete(t.Context(), "missing-user"); err != nil {
			t.Fatal(err)
		}
		got, err := c2.Get(t.Context(), "missing-user", time.Minute, func(context.Context) (testUser, error) {
			return testUser{ID: 7, Name: "Bob"}, nil
		})
		if err != nil || got.Name != "Bob" {
			t.Fatalf("got %+v, %v", got, err)
		}
	})

	t.Run("write failure returns loaded value and logs warning", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		c, client := newTestCache(t, prefix, WithLogger(logger))
		got, err := c.Get(t.Context(), "write-failure", time.Minute, func(context.Context) (string, error) {
			return "fresh", client.Close()
		})
		if err != nil || got != "fresh" {
			t.Fatalf("got %q, %v; want %q, nil", got, err, "fresh")
		}
		if !strings.Contains(logs.String(), "failed to write entry") {
			t.Fatalf("expected warning log, got %q", logs.String())
		}
	})

	t.Run("corrupt JSON self-heals and logs warning", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		c := newReplica(t, prefix, WithLogger(logger))
		if err := server.Set(t.Context(), "zodiac_cache:"+prefix+":corrupt", "{", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		got, err := c.Get(t.Context(), "corrupt", time.Minute, func(context.Context) (string, error) {
			return "repaired", nil
		})
		if err != nil || got != "repaired" {
			t.Fatalf("got %q, %v; want %q, nil", got, err, "repaired")
		}
		if !strings.Contains(logs.String(), "deleting corrupted entry") {
			t.Fatalf("expected corrupt entry warning, got %q", logs.String())
		}
		cached, err := peer.Get(t.Context(), "corrupt", time.Minute, unexpectedLoad)
		if err != nil || cached != "repaired" {
			t.Fatalf("cached %q, %v", cached, err)
		}
	})

	t.Run("expired lease allows peer takeover", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		if err := server.Set(ctx, "zodiac_cache:"+prefix+":dead-owner", "!zodiac:lease:dead", 50*time.Millisecond).Err(); err != nil {
			t.Fatal(err)
		}
		got, err := peer.Get(ctx, "dead-owner", time.Minute, func(context.Context) (string, error) {
			return "recovered", nil
		})
		if err != nil || got != "recovered" {
			t.Fatalf("got %q, %v; want %q", got, err, "recovered")
		}
	})

	t.Run("TTL jitter stays within bounds and entries expire", func(t *testing.T) {
		c := newReplica(t, prefix, WithTTLJitter(0.2))
		ttl := 10 * time.Second
		if _, err := c.Get(t.Context(), "jitter", ttl, func(context.Context) (string, error) {
			return "v", nil
		}); err != nil {
			t.Fatal(err)
		}
		pttl, err := server.PTTL(t.Context(), "zodiac_cache:"+prefix+":jitter").Result()
		if err != nil {
			t.Fatal(err)
		}
		if pttl < 7500*time.Millisecond || pttl > ttl {
			t.Fatalf("pttl = %v, want within [7.5s, 10s]", pttl)
		}

		noJitter := newReplica(t, prefix, WithTTLJitter(0))
		calls := 0
		for i := range 2 {
			if i > 0 {
				time.Sleep(60 * time.Millisecond)
			}
			v, err := noJitter.Get(t.Context(), "short-ttl", 40*time.Millisecond, func(context.Context) (string, error) {
				calls++
				return "v", nil
			})
			if err != nil || v != "v" {
				t.Fatalf("got %q, %v", v, err)
			}
		}
		if calls != 2 {
			t.Fatalf("loads = %d, want 2 after expiration", calls)
		}
	})

	t.Run("delete removes cached entry and ignores missing key", func(t *testing.T) {
		if _, err := owner.Get(t.Context(), "deletable", time.Minute, func(context.Context) (string, error) {
			return "v1", nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := owner.Delete(t.Context(), "deletable"); err != nil {
			t.Fatal(err)
		}
		if err := owner.Delete(t.Context(), "deletable"); err != nil {
			t.Fatalf("deleting missing key failed: %v", err)
		}
		got, err := peer.Get(t.Context(), "deletable", time.Minute, func(context.Context) (string, error) {
			return "v2", nil
		})
		if err != nil || got != "v2" {
			t.Fatalf("got %q, %v; want %q", got, err, "v2")
		}
	})

	t.Run("JSON marshal failure releases lease", func(t *testing.T) {
		c, err := New[any](server, prefix)
		if err != nil {
			t.Fatal(err)
		}
		// The retry must succeed before the five-second lease can expire.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err = c.Get(ctx, "unmarshalable", time.Minute, func(context.Context) (any, error) {
			return make(chan int), nil
		})
		var unsupported *json.UnsupportedTypeError
		if !errors.As(err, &unsupported) {
			t.Fatalf("expected marshal error, got %v", err)
		}
		got, err := c.Get(ctx, "unmarshalable", time.Minute, func(context.Context) (any, error) {
			return "ok", nil
		})
		if err != nil || got != "ok" {
			t.Fatalf("retry got %v, %v", got, err)
		}
	})
}

func TestLostClaimReplyReleasesLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	prefix := uuid.NewString()
	client := newRedisClient(t)
	lost := errors.New("claim reply lost")
	client.AddHook(afterScript(func(cmd *redis.Cmd) error {
		if token, ok := cmd.Val().(string); ok && strings.HasPrefix(token, "!zodiac:lease:") {
			return lost
		}
		return nil
	}))
	c, err := New[string](client, prefix)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Get(ctx, "user", time.Minute, func(context.Context) (string, error) {
		return "", errors.New("loaded after ambiguous claim")
	})
	if !errors.Is(err, lost) {
		t.Fatalf("expected claim error, got %v", err)
	}
	peer := newReplica(t, prefix)
	got, err := peer.Get(ctx, "user", time.Minute, func(context.Context) (string, error) {
		return "fresh", nil
	})
	if err != nil || got != "fresh" {
		t.Fatalf("peer blocked by orphan lease: %q, %v", got, err)
	}
}

func TestPersistentLeaseCanBeReclaimed(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	prefix := uuid.NewString()
	client := newRedisClient(t)
	key := "zodiac_cache:" + prefix + ":user"
	t.Cleanup(func() { client.Del(context.Background(), key) })
	if err := client.Set(ctx, key, "!zodiac:lease:stuck", 0).Err(); err != nil {
		t.Fatal(err)
	}
	c := newReplica(t, prefix)
	got, err := c.Get(ctx, "user", time.Minute, func(context.Context) (string, error) {
		return "fresh", nil
	})
	if err != nil || got != "fresh" {
		t.Fatalf("stuck lease: %q, %v", got, err)
	}
}

func TestRedisReadErrorSkipsLoader(t *testing.T) {
	client := redis.NewClient(&redis.Options{})
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := New[string](client, "offline")
	if err != nil {
		t.Fatal(err)
	}
	var called atomic.Bool
	_, err = c.Get(t.Context(), "user", time.Minute, func(context.Context) (string, error) {
		called.Store(true)
		return "unexpected", nil
	})
	if !errors.Is(err, redis.ErrClosed) || called.Load() {
		t.Fatalf("got %v, loader called = %t; want redis.ErrClosed without loading", err, called.Load())
	}
}

func TestInvalidArguments(t *testing.T) {
	if _, err := New[int](nil, "users"); err == nil {
		t.Fatal("accepted nil client")
	}
	var missing *redis.Client
	if _, err := New[int](missing, "users"); err == nil {
		t.Fatal("accepted typed nil client")
	}
	client := redis.NewClient(&redis.Options{})
	defer client.Close()

	if _, err := New[int](client, ""); err == nil {
		t.Fatal("accepted empty prefix")
	}
	if _, err := New[int](client, "a:b"); err == nil {
		t.Fatal("accepted ambiguous prefix")
	}
	if _, err := New[int](client, "users", WithLoadTimeout(0)); err == nil {
		t.Fatal("accepted zero load timeout")
	}
	if _, err := New[int](client, "users", WithLeaseTTL(time.Millisecond)); err == nil {
		t.Fatal("accepted lease TTL below 3ms")
	}
	for _, ratio := range []float64{-0.1, 1, 1.5, math.NaN()} {
		if _, err := New[int](client, "users", WithTTLJitter(ratio)); err == nil {
			t.Fatalf("accepted invalid jitter %v", ratio)
		}
	}
	if _, err := New[int](client, "users", WithNotFound(nil, time.Second)); err == nil {
		t.Fatal("accepted nil notFound error")
	}
	if _, err := New[int](client, "users", WithNotFound(errors.New("nf"), 0)); err == nil {
		t.Fatal("accepted zero notFound TTL")
	}

	c, err := New[int](client, "users", nil, WithLogger(nil))
	if err != nil {
		t.Fatalf("valid options failed: %v", err)
	}
	loader := func(context.Context) (int, error) { return 1, nil }
	if _, err := c.Get(t.Context(), "", time.Second, loader); err == nil {
		t.Fatal("accepted empty key")
	}
	if _, err := c.Get(t.Context(), "key", time.Second, nil); err == nil {
		t.Fatal("accepted nil loader")
	}
	if _, err := c.Get(t.Context(), "key", 0, loader); err == nil {
		t.Fatal("accepted zero TTL")
	}
	if _, err := c.Get(t.Context(), "key", 500*time.Microsecond, loader); err == nil {
		t.Fatal("accepted sub-millisecond TTL")
	}
	if _, err := c.Get(t.Context(), "key", -time.Second, loader); err == nil {
		t.Fatal("accepted negative TTL")
	}
	if err := c.Delete(t.Context(), ""); err == nil {
		t.Fatal("accepted empty delete key")
	}
}

func TestExpireMillis(t *testing.T) {
	opts := options{ttlJitter: 0.1}
	var reduced bool
	for range 64 {
		if ms := opts.expireMillis(2 * time.Millisecond); ms != 2 {
			t.Fatalf("2ms TTL lost precision: %dms", ms)
		}
		ms := opts.expireMillis(time.Second)
		if ms < 900 || ms > 1000 {
			t.Fatalf("1s TTL with 10%% jitter became %dms", ms)
		}
		reduced = reduced || ms < 1000
	}
	if !reduced {
		t.Fatal("jitter never reduced the TTL")
	}
}

func TestClusterRequiresPrimaryReads(t *testing.T) {
	client := redis.NewClusterClient(&redis.ClusterOptions{RouteByLatency: true})
	defer client.Close()
	if _, err := New[string](client, "users"); err == nil {
		t.Fatal("accepted cluster client that routes GET to replicas")
	}
}
