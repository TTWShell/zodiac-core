# Cache a database read with Redis

Use `cache` to avoid repeating the same database query across requests and
service replicas. Put the lookup behind one method, such as
`service.GetUser(ctx, "tenant-a:alice")`. Handlers and background jobs call
that method so the database query and cache lifetime stay in one place.

Your application needs Redis for these reads. If Redis cannot be read,
`Get` returns an error without falling back to the database.

## Choose a key that callers can share

The Redis database, prefix, and key together identify a cache entry.
**Share an entry only when every caller can use the same result.**
The loader is the function you pass to `Get` to query the database. A cache
hit skips it, and another caller's loader can handle a miss. If several
methods share an entry, their loaders must perform equivalent lookups.

Check permissions on every request outside the loader. If a public profile
and an admin view contain different fields, give them separate prefixes or
cache a common record and filter it for each caller.

Use the same Redis database and prefix on every replica. For a username
that is unique within a tenant, include both parts in the key.

| Key component | Example | Format |
|---|---|---|
| Prefix passed to `cache.New` | `myapp-users` | Nonempty string without `:` |
| Key passed to `Get` and `Delete` | `tenant-a:alice` | Nonempty string, may contain `:` |
| Redis key built by the cache | `zodiac_cache:myapp-users:tenant-a:alice` | `zodiac_cache:<prefix>:<key>` |

If tenant names or usernames can contain `:`, encode each part before
joining them to avoid collisions. The same Redis key holds the cached user,
a missing-record marker, or a temporary lease while a caller loads the user.

## Create the cache at startup

Use ZodiacCore v0.5.0 or later and a Redis server that allows Lua scripts.
Reuse your application's `*redis.Client` or `*redis.ClusterClient` and close
it at shutdown. Read from the primary so subsequent reads see invalidations.
`cache.New` rejects Redis Cluster clients with `ReadOnly` enabled, including
those using `RouteByLatency` or `RouteRandomly`.

The following snippets form one Go file. Adapt `User` and `Repository` to
your application. Run `go mod tidy` after adding the imports.

```go
package users

import (
    "context"
    "errors"
    "fmt"
    "log/slog"
    "time"

    "github.com/redis/go-redis/v9"

    "github.com/TTWShell/zodiac-core/cache"
)

var ErrNotFound = errors.New("user not found")

type User struct {
    DisplayName string `json:"display_name"`
}

type Repository interface {
    Find(ctx context.Context, key string) (*User, error)
    SetDisplayName(ctx context.Context, key, name string) error
}

type Service struct {
    repo  Repository
    users *cache.Cache[*User]
}

func NewService(repo Repository, client redis.UniversalClient, logger *slog.Logger) (*Service, error) {
    users, err := cache.New[*User](client, "myapp-users",
        cache.WithLoadTimeout(2*time.Second),
        cache.WithNotFound(ErrNotFound, 15*time.Second),
        cache.WithLogger(logger),
    )
    if err != nil {
        return nil, err
    }
    return &Service{repo: repo, users: users}, nil
}
```

Create the service once and reuse it across requests. Each caller receives
its own JSON-decoded copy, even on the first load. Choose a type whose
required fields survive a JSON round trip. If the JSON format changes
incompatibly, use a new prefix such as `myapp-users-v2`.

## Read by string key

```go
func (s *Service) GetUser(ctx context.Context, key string) (*User, error) {
    return s.users.Get(ctx, key, time.Minute, func(loadCtx context.Context) (*User, error) {
        return s.repo.Find(loadCtx, key)
    })
}
```

On a miss, `Get` acquires a renewable lease before calling `Find`. The
one-minute TTL starts when Redis stores the user. With default jitter, the
entry expires after 54 to 60 seconds. A hit leaves the expiry unchanged,
even if the caller passes a different TTL.

Pass `loadCtx` to the database. A shared load can outlive the request that
started it, so avoid capturing that request's transaction or other resources
that close when the request ends.

### Handle a missing user

Have `Find` return `ErrNotFound` for a missing user. Callers can use
`errors.Is(err, ErrNotFound)` for both the initial read and later hits.

| What `Find` returns | What `GetUser` returns | What Redis caches in this example |
|---|---|---|
| A user and `nil` | A copy of the user and `nil` | The user for up to one minute |
| An error matching `ErrNotFound` via `errors.Is` | `nil, ErrNotFound`, even if the loader wrapped it | A missing-record marker for up to 15 seconds |
| `nil, nil` | `nil, nil` | JSON `null` for up to one minute |
| Any other repository error | `nil` and the original error | Nothing |

If you omit `WithNotFound`, `ErrNotFound` is an ordinary uncached error.
Use the same target and TTL on every replica or omit the option everywhere,
including during rolling deployments. A replica without this option treats
a marker as invalid JSON.

## Invalidate after a committed write

After the database commits, call `Delete` for each affected key in every
prefix that caches the changed data. Here `repo.SetDisplayName` returns
success only after commit. The username stays the same, so the service
invalidates just the key it read.

```go
func (s *Service) SetDisplayName(ctx context.Context, key, name string) error {
    if err := s.repo.SetDisplayName(ctx, key, name); err != nil {
        return err
    }
    invalidateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
    defer cancel()
    if err := s.users.Delete(invalidateCtx, key); err != nil {
        return fmt.Errorf("user %q updated, cache invalidation failed: %w", key, err)
    }
    return nil
}
```

The separate deadline lets `Delete` run even if the client disconnects.
If invalidation fails, the write has already committed and stale data may
remain until expiry. Retry `Delete` for the affected key.

- After creating a user, clear any cached missing result for the new key.
- After deleting a user, clear the old key.
- If the username changes from `alice` to `bob`, delete both
  `tenant-a:alice` and `tenant-a:bob`. The old key may hold the user and
  the new key may hold a missing-record marker.

A successful `Delete` removes the cached entry or lease. Readers already
waiting on the old load may still receive its result. That load cannot
repopulate the key, and new reads on any replica cannot join it.

## Check that caching works

Choose two uncached keys, one for an existing user and one for a missing
user. Count calls to `repo.Find` with Redis available.

1. Call `service.GetUser(ctx, "tenant-a:alice")` twice before expiry. Expect
   one database lookup, even if a second replica handles the second call.
2. Call `service.SetDisplayName(ctx, "tenant-a:alice", "Alicia")`. After it
   succeeds, the next read should query the database and return `Alicia`.
3. Read a missing username twice within 10 seconds. Both calls should
   return `ErrNotFound` with only one lookup for that name.

## Set timeouts and expiration

Give the request context a deadline to bound how long the caller waits,
including time spent waiting for another replica. Set
`ContextTimeoutEnabled: true` on the Redis client to apply context deadlines
to socket operations. Choose connection and I/O timeouts that fit the request.

| Setting | Default | What it controls |
|---|---|---|
| `Get` TTL | Required | Lifetime of a newly cached value, at least 1 ms |
| `WithNotFound(target, ttl)` | Disabled | Lifetime of a missing-record marker, at least 1 ms. Supply a non-nil target error |
| `WithTTLJitter(ratio)` | `0.1` | Randomly shortens both lifetimes by up to the given fraction, in whole milliseconds. Use `0` to disable it. Valid range is `[0, 1)` |
| `WithLoadTimeout(d)` | `30s` | Time for one shared database read and JSON encoding. Must be positive |
| `WithLeaseTTL(d)` | `5s` | How long a lease survives without renewal, at least 3 ms |

## Handle concurrent requests and failures

Within one `Cache` instance, callers that join the same load share its
result or error. Each can cancel independently. When the last local caller
leaves, the cache cancels the loader's context. On a load timeout, remaining
local callers receive `context.DeadlineExceeded`. The cache stops renewing
the lease, attempts to release it, and discards late results. The loader
must honor its context to stop the underlying work.

Other replicas poll Redis for the result. If the lease expires or is
released without a cached result, a waiting replica can acquire a new lease
and run its own loader. It does not receive the original loader's error or
timeout. Keep the loader safe to run more than once.

| Failure | What the caller sees |
|---|---|
| Redis read or lease acquisition fails | `Get` returns the error without querying the database |
| Redis fails to store a successfully loaded value | `Get` still returns the loaded value |
| JSON decoding fails | `Get` removes the entry only if unchanged and retries the read once. A cleanup error or a second decoding error reaches the caller |

Pass `cache.WithLogger(logger)` to log Redis write failures, invalid entries,
and lease renewal or cleanup errors. Logging is off by default.
