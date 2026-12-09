package cache_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/TTWShell/zodiac-core/cache"
)

func TestCache(t *testing.T) {
	url := os.Getenv("ZODIAC_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set ZODIAC_TEST_REDIS_URL to run the Redis tests")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	prefix := uuid.NewString()
	open := func() (*cache.Cache[string], *redis.Client) {
		client := redis.NewClient(opts)
		t.Cleanup(func() { _ = client.Close() })
		c, err := cache.New[string](client, prefix)
		if err != nil {
			t.Fatal(err)
		}
		return c, client
	}
	owner, server := open()
	peer, _ := open()
	unexpected := func(context.Context) (string, error) {
		return "", errors.New("unexpected load")
	}

	for _, name := range []string{"contended miss", "delete during load", "owner cancels", "waiter cancels"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			const ttl = time.Minute
			started, release := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			done := make(chan error, 1)
			leader, stop := context.WithCancel(ctx)
			defer stop()
			go func() {
				_, err := owner.Get(leader, name, ttl, func(ctx context.Context) (string, error) {
					close(started)
					select {
					case <-ctx.Done():
						return "", ctx.Err()
					case <-release:
						return "first", nil
					}
				})
				done <- err
			}()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("owner did not start: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			waiter, stopWaiting := context.WithCancel(ctx)
			defer stopWaiting()
			type result struct {
				value string
				err   error
			}
			read := make(chan result, 1)
			var loads atomic.Int32
			go func() {
				value, err := peer.Get(waiter, name, ttl, func(context.Context) (string, error) {
					loads.Add(1)
					return "second", nil
				})
				read <- result{value, err}
			}()
			// Observe actual contention before releasing or canceling either caller.
			channel := "zodiac_cache:" + prefix + ":" + name
			for {
				n, err := server.PubSubNumSub(ctx, channel).Result()
				if err != nil {
					t.Fatal(err)
				}
				if n[channel] > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			want := "first"
			switch name {
			case "delete during load":
				if err := peer.Delete(ctx, name); err != nil {
					t.Fatal(err)
				}
				want = "second"
			case "owner cancels":
				stop()
				want = "second"
			case "waiter cancels":
				stopWaiting()
			default:
				finish()
			}
			got := <-read
			if name == "waiter cancels" {
				if !errors.Is(got.err, context.Canceled) {
					t.Fatalf("waiter error: %v", got.err)
				}
			} else if got.err != nil || got.value != want {
				t.Fatalf("waiter got %q, %v; want %q", got.value, got.err, want)
			}
			finish()
			err := <-done
			if name == "owner cancels" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("owner error: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}

			stored, err := peer.Get(ctx, name, ttl, unexpected)
			if err != nil || stored != want || (loads.Load() == 0) != (want == "first") {
				t.Fatalf("stored %q, error %v, peer loads %d", stored, err, loads.Load())
			}
		})
	}

	t.Run("loader panic releases lease", func(t *testing.T) {
		func() {
			defer func() {
				if recover() != "broken" {
					t.Error("expected loader panic")
				}
			}()
			_, _ = owner.Get(t.Context(), "panic", time.Minute, func(context.Context) (string, error) { panic("broken") })
		}()
		got, err := peer.Get(t.Context(), "panic", time.Second, func(context.Context) (string, error) { return "ok", nil })
		if err != nil || got != "ok" {
			t.Fatalf("retry: %q, %v", got, err)
		}
	})

	t.Run("typed nil is a cached JSON null", func(t *testing.T) {
		c, err := cache.New[*int](server, prefix)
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

	t.Run("cancel on claim releases the lease", func(t *testing.T) {
		c, client := open()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client.AddHook(cancelOnClaim{cancel})
		_, err := c.Get(ctx, "cancel-claim", time.Minute, unexpected)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		// A second client can take over within a fraction of the 10-second lease.
		got, err := peer.Get(t.Context(), "cancel-claim", time.Second, func(context.Context) (string, error) {
			return "fresh", nil
		})
		if err != nil || got != "fresh" {
			t.Fatalf("retry got %q, %v", got, err)
		}
	})

	t.Run("write failure preserves the loaded value and error", func(t *testing.T) {
		c, client := open()
		got, err := c.Get(t.Context(), "write-failure", time.Minute, func(context.Context) (string, error) {
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			return "fresh", nil
		})
		if got != "fresh" || !errors.Is(err, redis.ErrClosed) {
			t.Fatalf("got %q, %v", got, err)
		}
	})

	t.Run("invalid JSON reaches caller", func(t *testing.T) {
		if err := server.Set(t.Context(), "zodiac_cache:"+prefix+":invalid", "{", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		var syntax *json.SyntaxError
		if _, err := owner.Get(t.Context(), "invalid", time.Minute, unexpected); !errors.As(err, &syntax) {
			t.Fatalf("expected decode error, got %v", err)
		}
	})
}

// Cancel immediately after Redis acknowledges the claim, before Get sees the reply.
type cancelOnClaim struct{ cancel context.CancelFunc }

func (h cancelOnClaim) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h cancelOnClaim) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h cancelOnClaim) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if err == nil && (cmd.Name() == "evalsha" || cmd.Name() == "eval") {
			h.cancel()
		}
		return err
	}
}

func TestRedisReadErrorSkipsLoader(t *testing.T) {
	client := redis.NewClient(&redis.Options{})
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := cache.New[string](client, "offline")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Get(t.Context(), "user", time.Minute, func(context.Context) (string, error) {
		t.Fatal("loader called without a lease")
		return "", nil
	})
	if !errors.Is(err, redis.ErrClosed) {
		t.Fatalf("got %v, want redis.ErrClosed", err)
	}
}

func TestInvalidArguments(t *testing.T) {
	if _, err := cache.New[int](nil, "users"); err == nil {
		t.Fatal("accepted nil client")
	}
	var missing *redis.Client
	if _, err := cache.New[int](missing, "users"); err == nil {
		t.Fatal("accepted typed nil client")
	}
	client := redis.NewClient(&redis.Options{})
	defer client.Close()
	if _, err := cache.New[int](client, "a:b"); err == nil {
		t.Fatal("accepted ambiguous prefix")
	}
	c, err := cache.New[int](client, "users")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(t.Context(), "key", 0, func(context.Context) (int, error) { return 1, nil }); err == nil {
		t.Fatal("accepted zero TTL")
	}
}
