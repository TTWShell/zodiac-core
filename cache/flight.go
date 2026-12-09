package cache

import (
	"context"
	"sync"
)

// A flight belongs to one observed lease, never to a key alone. A local
// loader and callers observing its token share the same result. For a remote
// owner, the local callers share one poller until that token changes.
type flightGroup struct {
	mu     sync.Mutex
	active map[lease]*flight
}

type flight struct {
	waiters int // protected by flightGroup.mu
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	result  result // published by closing done
}

func (g *flightGroup) join(ctx context.Context, id lease) (*flight, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if f := g.active[id]; f != nil {
		f.waiters++
		return f, false
	}
	shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
	f := &flight{waiters: 1, ctx: shared, cancel: cancel, done: make(chan struct{})}
	if g.active == nil {
		g.active = make(map[lease]*flight)
	}
	g.active[id] = f
	return f, true
}

// leave returns true when the last caller leaves. Cancel outside the lock.
func (g *flightGroup) leave(id lease, f *flight) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	f.waiters--
	if f.waiters > 0 {
		return false
	}
	delete(g.active, id)
	return true
}

func (g *flightGroup) do(ctx context.Context, id lease, work func(context.Context) (string, error)) (string, error) {
	f, start := g.join(ctx, id)
	defer func() {
		if g.leave(id, f) {
			f.cancel()
		}
	}()
	if start {
		go func() {
			defer close(f.done)
			f.result = invoke(f.ctx, work)
		}()
	}

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-f.done:
		return f.result.unpack()
	}
}

// Capture panics at goroutine boundaries and rethrow them in waiting callers.
type result struct {
	raw      string
	err      error
	panicVal any
}

func invoke(ctx context.Context, work func(context.Context) (string, error)) (r result) {
	defer func() { r.panicVal = recover() }()
	r.raw, r.err = work(ctx)
	return r
}

func (r result) unpack() (string, error) {
	if r.panicVal != nil {
		panic(r.panicVal)
	}
	return r.raw, r.err
}
