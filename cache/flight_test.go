package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type getResult[T any] struct {
	value T
	err   error
}

func getAsync[T any](ctx context.Context, c *Cache[T], key string, load func(context.Context) (T, error)) <-chan getResult[T] {
	result := make(chan getResult[T], 1)
	go func() {
		v, err := c.Get(ctx, key, time.Minute, load)
		result <- getResult[T]{v, err}
	}()
	return result
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	var result T
	select {
	case result = <-ch:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return result
}

// startBlockedGet waits until the loader has started and returns a function to release it.
func startBlockedGet[T any](t *testing.T, ctx context.Context, c *Cache[T], key string, value T, err error) (<-chan getResult[T], func()) {
	t.Helper()
	started, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	result := getAsync(ctx, c, key, func(ctx context.Context) (T, error) {
		close(started)
		select {
		case <-release:
			return value, err
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	})
	select {
	case <-started:
	case got := <-result:
		t.Fatalf("loader for %q did not start: got %v, %v", key, got.value, got.err)
	case <-ctx.Done():
		t.Fatalf("waiting for loader for %q: %v", key, ctx.Err())
	}
	return result, finish
}

func waitForWaiters[T any](t *testing.T, ctx context.Context, c *Cache[T], key string, want int) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		got := activeWaiters(c, key)
		if got == want {
			return
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("local waiters for %q: got %d, want %d: %v", key, got, want, ctx.Err())
		}
	}
}

// activeWaiters counts callers sharing a single lease for key.
func activeWaiters[T any](c *Cache[T], key string) int {
	fullKey := c.prefix + key
	g := &c.flights
	g.mu.Lock()
	defer g.mu.Unlock()

	var waiters int
	for lease, f := range g.active {
		if lease.key == fullKey {
			waiters = max(waiters, f.waiters)
		}
	}
	return waiters
}

func TestCacheFlights(t *testing.T) {
	prefix := uuid.NewString()
	owner, server := newTestCache(t, prefix)
	peer := newReplica(t, prefix)

	for _, name := range []string{"contended miss", "delete during load", "owner cancels", "waiter cancels"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			const ttl = time.Minute

			peerCache := newReplica(t, prefix)

			leader, stop := context.WithCancel(ctx)
			defer stop()
			done, finish := startBlockedGet(t, leader, owner, name, "first", nil)

			waiter, stopWaiting := context.WithCancel(ctx)
			defer stopWaiting()
			var loads atomic.Int32
			read := getAsync(waiter, peerCache, name, func(context.Context) (string, error) {
				loads.Add(1)
				return "second", nil
			})
			// Observe actual contention before releasing, deleting, or canceling.
			waitForWaiters(t, ctx, peerCache, name, 1)

			want := "first"
			switch name {
			case "delete during load":
				if err := peerCache.Delete(ctx, name); err != nil {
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
			got := receive(t, ctx, read)
			if name == "waiter cancels" {
				if !errors.Is(got.err, context.Canceled) {
					t.Fatalf("waiter error: %v", got.err)
				}
			} else if got.err != nil || got.value != want {
				t.Fatalf("waiter got %q, %v; want %q", got.value, got.err, want)
			}
			finish()
			err := receive(t, ctx, done).err
			if name == "owner cancels" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("owner error: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}

			stored, err := peer.Get(ctx, name, ttl, unexpectedLoad)
			if err != nil || stored != want || (loads.Load() == 0) != (want == "first") {
				t.Fatalf("stored %q, error %v, peer loads %d", stored, err, loads.Load())
			}
		})
	}

	t.Run("local waiters share one load and cancel independently", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		c := newReplica(t, prefix)

		ctx1, cancel1 := context.WithCancel(ctx)
		defer cancel1()
		ctx2, cancel2 := context.WithCancel(ctx)
		defer cancel2()

		ch1, release := startBlockedGet(t, ctx1, c, "local-share", "shared", nil)
		ch2 := getAsync(ctx2, c, "local-share", unexpectedLoad)
		ch3 := getAsync(ctx, c, "local-share", unexpectedLoad)
		waitForWaiters(t, ctx, c, "local-share", 3)

		// Canceling the initiator and a follower must not abort the load.
		cancel1()
		if r := receive(t, ctx, ch1); !errors.Is(r.err, context.Canceled) {
			t.Fatalf("caller 1 got %q, %v; want context.Canceled", r.value, r.err)
		}
		cancel2()
		if r := receive(t, ctx, ch2); !errors.Is(r.err, context.Canceled) {
			t.Fatalf("caller 2 got %q, %v; want context.Canceled", r.value, r.err)
		}

		release()
		if r := receive(t, ctx, ch3); r.err != nil || r.value != "shared" {
			t.Fatalf("caller 3 got %q, %v; want %q", r.value, r.err, "shared")
		}
	})

	t.Run("all local waiters canceling aborts loader and releases lease", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		c := newReplica(t, prefix)

		started, aborted := make(chan struct{}), make(chan struct{})
		ctx1, cancel1 := context.WithCancel(ctx)
		ctx2, cancel2 := context.WithCancel(ctx)
		defer cancel1()
		defer cancel2()

		ch1 := getAsync(ctx1, c, "local-abort", func(ctx context.Context) (string, error) {
			close(started)
			<-ctx.Done()
			close(aborted)
			return "", ctx.Err()
		})
		receive(t, ctx, started)
		ch2 := getAsync(ctx2, c, "local-abort", unexpectedLoad)
		waitForWaiters(t, ctx, c, "local-abort", 2)

		cancel1()
		cancel2()
		for _, ch := range []<-chan getResult[string]{ch1, ch2} {
			if err := receive(t, ctx, ch).err; !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want context.Canceled", err)
			}
		}
		receive(t, ctx, aborted)

		// Another process can immediately take over without waiting for leaseTTL.
		got, err := peer.Get(ctx, "local-abort", time.Minute, func(context.Context) (string, error) {
			return "recovered", nil
		})
		if err != nil || got != "recovered" {
			t.Fatalf("retry got %q, %v", got, err)
		}
	})

	t.Run("local waiters receive isolated copies", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		c, err := New[*testUser](server, prefix)
		if err != nil {
			t.Fatal(err)
		}
		user := &testUser{ID: 1, Name: "Alice"}
		ch1, release := startBlockedGet(t, ctx, c, "isolated-user", user, nil)
		ch2 := getAsync(ctx, c, "isolated-user", func(context.Context) (*testUser, error) {
			return nil, errors.New("unexpected load")
		})
		waitForWaiters(t, ctx, c, "isolated-user", 2)
		release()
		first, second := receive(t, ctx, ch1), receive(t, ctx, ch2)
		if first.err != nil || second.err != nil || first.value == nil || second.value == nil {
			t.Fatalf("expected two users, got %+v and %+v", first, second)
		}
		first.value.Name = "Mutated"
		if second.value.Name != "Alice" {
			t.Fatalf("shared pointer mutated: second name = %q", second.value.Name)
		}
	})

	t.Run("local load error is shared without convoy", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		c := newReplica(t, prefix)
		wantErr := errors.New("db unavailable")
		ch1, release := startBlockedGet(t, ctx, c, "local-err", "", wantErr)
		ch2 := getAsync(ctx, c, "local-err", unexpectedLoad)
		ch3 := getAsync(ctx, c, "local-err", unexpectedLoad)
		waitForWaiters(t, ctx, c, "local-err", 3)
		release()
		for _, ch := range []<-chan getResult[string]{ch1, ch2, ch3} {
			if err := receive(t, ctx, ch).err; !errors.Is(err, wantErr) {
				t.Fatalf("got %v, want %v", err, wantErr)
			}
		}
	})

	t.Run("delete prevents joining an old local load", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		c := newReplica(t, prefix)
		staleDone, release := startBlockedGet(t, ctx, c, "local-delete", "stale", nil)

		if err := c.Delete(ctx, "local-delete"); err != nil {
			t.Fatal(err)
		}
		fresh, err := c.Get(ctx, "local-delete", time.Minute, func(context.Context) (string, error) {
			return "fresh", nil
		})
		if err != nil || fresh != "fresh" {
			t.Fatalf("got %q, %v; want %q", fresh, err, "fresh")
		}
		release()
		if got := receive(t, ctx, staleDone); got.err != nil || got.value != "stale" {
			t.Fatalf("stale caller got %q, %v", got.value, got.err)
		}
		stored, err := c.Get(ctx, "local-delete", time.Minute, unexpectedLoad)
		if err != nil || stored != "fresh" {
			t.Fatalf("stored %q, %v; want %q", stored, err, "fresh")
		}
	})

	t.Run("cancel on claim releases the lease", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		c, client := newTestCache(t, prefix, WithLeaseTTL(5*time.Second))
		reqCtx, reqCancel := context.WithCancel(ctx)
		defer reqCancel()
		client.AddHook(afterScript(func(*redis.Cmd) error {
			reqCancel()
			return nil
		}))
		_, err := c.Get(reqCtx, "cancel-claim", time.Minute, func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		// A second client can take over well before the 5-second lease expires.
		got, err := peer.Get(ctx, "cancel-claim", time.Second, func(context.Context) (string, error) {
			return "fresh", nil
		})
		if err != nil || got != "fresh" {
			t.Fatalf("retry got %q, %v", got, err)
		}
	})

	t.Run("heartbeat extends short lease during slow load", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		const leaseTTL = 150 * time.Millisecond
		slowOwner := newReplica(t, prefix, WithLeaseTTL(leaseTTL))
		slowPeer := newReplica(t, prefix, WithLeaseTTL(leaseTTL))

		done, release := startBlockedGet(t, ctx, slowOwner, "slow-load", "slow", nil)
		read := getAsync(ctx, slowPeer, "slow-load", unexpectedLoad)
		waitForWaiters(t, ctx, slowPeer, "slow-load", 1)
		// Keep the loader blocked across two lease periods after the peer observes it.
		receive(t, ctx, time.After(2*leaseTTL))
		release()

		if got := receive(t, ctx, done); got.err != nil || got.value != "slow" {
			t.Fatalf("owner got %q, %v", got.value, got.err)
		}
		if got := receive(t, ctx, read); got.err != nil || got.value != "slow" {
			t.Fatalf("peer got %q, %v; want shared result", got.value, got.err)
		}
	})

}

func TestRemoteDeleteInvalidatesLocalLoad(t *testing.T) {
	missing := errors.New("missing")
	for _, tc := range []struct {
		name   string
		old    string
		oldErr error
		refill bool
	}{
		{name: "update and refill on peer", old: "stale", refill: true},
		{name: "create and leave key empty", oldErr: missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			prefix := uuid.NewString()
			owner := newReplica(t, prefix, WithNotFound(missing, time.Minute))
			peer := newReplica(t, prefix, WithNotFound(missing, time.Minute))

			old, release := startBlockedGet(t, ctx, owner, "user", tc.old, tc.oldErr)
			if err := peer.Delete(ctx, "user"); err != nil {
				t.Fatal(err)
			}

			// A read starting after Delete must finish before the stale loader returns.
			load := func(context.Context) (string, error) { return "fresh", nil }

			if tc.refill {
				if got, err := peer.Get(ctx, "user", time.Minute, load); err != nil || got != "fresh" {
					t.Fatalf("peer refill got %q, %v", got, err)
				}
				load = unexpectedLoad
			}
			if got, err := owner.Get(ctx, "user", time.Minute, load); err != nil || got != "fresh" {
				t.Fatalf("read after remote delete got %q, %v", got, err)
			}

			release()
			if got := receive(t, ctx, old); got.value != tc.old || !errors.Is(got.err, tc.oldErr) {
				t.Fatalf("original read got %q, %v", got.value, got.err)
			}
			if got, err := peer.Get(ctx, "user", time.Minute, unexpectedLoad); err != nil || got != "fresh" {
				t.Fatalf("stored value after stale load finished = %q, %v", got, err)
			}
		})
	}
}

func TestSharedLoadTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	prefix := uuid.NewString()
	owner := newReplica(t, prefix, WithLoadTimeout(500*time.Millisecond))
	peer := newReplica(t, prefix)

	short, stop := context.WithTimeout(ctx, 250*time.Millisecond)
	defer stop()
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	first := getAsync(short, owner, "slow", func(loadCtx context.Context) (string, error) {
		started <- loadCtx
		// Simulate a database driver that ignores cancellation.
		select {
		case <-release:
			return "stale", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	loadCtx := receive(t, ctx, started)
	second := getAsync(ctx, owner, "slow", func(context.Context) (string, error) {
		return "", errors.New("unexpected second loader")
	})
	waitForWaiters(t, ctx, owner, "slow", 2)
	if got := receive(t, ctx, first); !errors.Is(got.err, context.DeadlineExceeded) || loadCtx.Err() != nil {
		t.Fatalf("first caller error = %v, shared loader error = %v", got.err, loadCtx.Err())
	}
	if got := receive(t, ctx, second); !errors.Is(got.err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("second caller error = %v, request context error = %v", got.err, ctx.Err())
	}
	if !errors.Is(loadCtx.Err(), context.DeadlineExceeded) {
		t.Fatalf("loader context error = %v, want deadline exceeded", loadCtx.Err())
	}

	// The original callback is still blocked and the five-second lease cannot have expired.
	got, err := peer.Get(ctx, "slow", time.Minute, func(context.Context) (string, error) { return "fresh", nil })
	if err != nil || got != "fresh" {
		t.Fatalf("peer takeover got %q, %v", got, err)
	}
}

func TestDelayedHeartbeatDoesNotBlockLoad(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client := newRedisClient(t)
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var delayed atomic.Bool
	client.AddHook(afterScript(func(cmd *redis.Cmd) error {
		// While the loader is blocked, the first integer reply is a renewal.
		if cmd.Val() == int64(1) && delayed.CompareAndSwap(false, true) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil
	}))
	c, err := New[string](client, uuid.NewString(), WithLeaseTTL(600*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	done, finish := startBlockedGet(t, ctx, c, "user", "loaded", nil)
	receive(t, ctx, started)
	finish()
	if got := receive(t, ctx, done); got.err != nil || got.value != "loaded" {
		t.Fatalf("loading while refresh pending: %+v", got)
	}
}
