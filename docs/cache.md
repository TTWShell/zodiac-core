# Cache a database read with Redis

Use `github.com/TTWShell/zodiac-core/cache` in the service that reads and
writes the record. The examples assume a user repository with `Find` and
`Rename` methods. The Redis connection must allow Lua scripting.

## Create the cache at startup

Reuse your application's `*redis.Client` or `*redis.ClusterClient` from
`github.com/redis/go-redis/v9`. The application owns the client and closes it
at shutdown. Use primary reads so that a completed invalidation is visible
to the next request. `New` rejects a Cluster client with `ReadOnly` enabled,
including clients configured with `RouteByLatency` or `RouteRandomly`.

Set `ContextTimeoutEnabled: true` on the Redis client to apply context
deadlines to socket operations. Choose connection and I/O timeouts that fit
your request budget.

```go
users, err := cache.New[*User](client, "myapp-users",
    cache.WithLoadTimeout(2*time.Second),
    cache.WithNotFound(ErrNotFound, 15*time.Second),
    cache.WithLogger(logger),
)
if err != nil {
    return err
}
```

Pass `users` to the service and store it as `s.users` of type
`*cache.Cache[*User]`. Use the same Redis database and prefix on every replica.
Choose a distinct prefix for each kind of cached data, and version the prefix
(for example `myapp-users-v2`) when making breaking changes to the JSON shape.
A prefix must be nonempty and cannot contain `:`. Include all dimensions that
affect the result in the key, such as tenant ID when record IDs are tenant-local.
Each caller gets its own JSON-decoded copy, including the caller that loaded
the record. Choose a type that preserves the required fields through a JSON
round trip.

## Configure expiration and timeouts

- `cache.WithLoadTimeout(d)` limits a shared database read and JSON encoding
  (default `30s`). On expiry, callers still waiting on that load in the same
  `Cache` instance receive `context.DeadlineExceeded`. The cache stops renewing
  the lease, attempts to release it and discards any late result. The loader
  must honor its context to stop the underlying work.
- `cache.WithNotFound(target, ttl)` caches a short negative entry when the
  loader returns an error matching `target` via `errors.Is`.
- `cache.WithTTLJitter(ratio)` reduces positive and negative entry lifetimes
  by a random fraction (default up to 10%). TTLs are measured in whole
  milliseconds. Set the ratio to zero to disable jitter.
- `cache.WithLeaseTTL(d)` sets how long an in-flight Redis lease stays valid
  without heartbeat renewal if a replica crashes (default `5s`).
- `cache.WithLogger(logger)` logs non-fatal degradation events such as Redis
  write failures, corrupted entries, and lease cleanup errors.

## Read by ID

```go
func (s *Service) Get(ctx context.Context, id int64) (*User, error) {
    key := strconv.FormatInt(id, 10)
    return s.users.Get(ctx, key, time.Minute, func(ctx context.Context) (*User, error) {
        return s.repo.Find(ctx, id)
    })
}
```

The TTL passed to `Get` controls how long the value stays cached. Give the
request its own deadline to bound the caller's wait, including time spent
waiting for another replica.

Each read checks Redis first. Within one `Cache` instance, callers that join
the same load share its result or error and can cancel independently. The
loader keeps running while local callers still need it, up to the load timeout.
Pass the callback's context to the database and avoid capturing resources that
close when the initiating request returns.

Other replicas poll Redis for a cached value or a negative entry. They do
not receive the loader's errors or timeouts. If the lease is released or
expires without a cached result, a waiting replica can acquire a new lease
and query the database again.

Redis read errors fail closed and reach the caller instead of bypassing the
lease and flooding the database. If the database read succeeds but writing to
Redis fails, `Get` logs a warning (when a logger is configured) and still
returns the loaded value. Corrupted JSON entries are deleted and reloaded once.

Returning `nil, nil` caches JSON `null`. To cache a missing record for a
shorter TTL, return a domain error such as `ErrNotFound` and configure
`cache.WithNotFound`. Without this option, a later request retries the lookup.

Keep the same negative caching policy on every replica sharing a prefix,
including during rolling deployments. Use the same missing-record error and
TTL everywhere, or omit `WithNotFound` everywhere. A replica without the
option treats a negative entry as corrupt JSON and deletes it.

## Invalidate after a committed write

Use the same key for invalidation. Here `repo.Rename` returns success after
the database commit.

```go
func (s *Service) Rename(ctx context.Context, id int64, name string) error {
    if err := s.repo.Rename(ctx, id, name); err != nil {
        return err
    }
    invalidateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
    defer cancel()
    if err := s.users.Delete(invalidateCtx, strconv.FormatInt(id, 10)); err != nil {
        return fmt.Errorf("user %d updated, cache invalidation failed: %w", id, err)
    }
    return nil
}
```

The separate deadline lets invalidation finish if the HTTP client disconnects
after the commit. A successful `Delete` removes the Redis value or lease.
Readers that already observed the old lease may still receive the old result.
They cannot write it back, and new reads on any replica cannot join that load.
Invalidate after creating a record too if missing records can be cached.

If invalidation fails, the database change is already
committed and a cached value may remain until it expires. Retry `Delete` for
that key if the application needs earlier invalidation.
