# ZodiacCore Go Audit Checklist

Rules are grouped by `github.com/TTWShell/zodiac-core` module with the minimum version (`Since`) that introduced each capability. When running from the bundled fallback against an older `go.mod` version, skip rules whose `Since` version is newer than the target project's `zodiac-core` version.

## Severity Definitions

- **P0 (Blocker)**: Security vulnerabilities, sensitive data leakage, SQL injection, or connection/resource leaks.
- **P1 (Governance Gap)**: Broken API contract, lost request correlation, missing error classification, cache/pagination correctness bugs, or missing production timeouts/validation.
- **P2 (Consistency & Performance)**: Non-blocking polish, timezone consistency, suboptimal raw SQL counting, or engineering hygiene issues.

---

## 0. Architecture & Module Consistency (recommended) — Since v0.9.0

These rules are **recommendations**, not mandates; ZodiacCore does not require a particular architecture. Apply them to `scaffold-conformant` projects, report deviations in `custom-wiring` projects as notes, and mark them `N/A` for `library-only`. Severity is P2 unless the deviation also breaks a rule in sections 1-7.

### P2
- **Business modules inconsistent with each other**: Sibling business modules differ in structure, wiring, error mapping, or logging without a reason. Compare against the majority convention (or the `scaffold` shape below) and check:
  - the same module layout (service package, transport package, DI module);
  - the same way of mapping domain errors to `response.*` in the transport layer;
  - the same way of obtaining loggers, config, and DB handles.
  - *Fix*: Align the outlier module with the dominant convention, or document the intentional exception.
- **No single composition root**: Dependencies constructed in several places (for example `New...` calls in handlers or `init()`), instead of one assembly point such as `internal/app`.
- **Transport leaks into business logic**: Business/service packages import transport or router packages (`transport/http`, `transport/huma`, `chi`, `huma`) or return `response.*` errors; domain errors should be mapped in the transport layer.
- **Handlers bypass the service layer**: HTTP handlers access `*gorm.DB`, Redis, or upstream clients directly instead of calling a service.
- **Feature not isolated as a module**: A business feature not exposed as its own DI module (for example `fx.Module`) or package in a project that otherwise uses one module per feature.
- **Scaffold reference shape** (for comparison only): `cmd/` entrypoints, `internal/app` composition root, `internal/config`, `internal/database`, `internal/httpserver`, `internal/health`, and per feature `internal/<feature>` (service, domain errors, `Module` providing the service) plus `internal/<feature>/<feature>http` (handlers and `Module` registering routes).

---

## 1. HTTP, Huma & Error Handling (`response`, `transport/http`, `transport/huma`) — Since v0.1.0

### P0
- **Sensitive internal details leaked in public errors**: Passing raw `err.Error()`, SQL/driver errors, `httpclient.Error.Cause`, or upstream response bodies into `response.Error.Message` or `response.Error.Data`.
  - *Fix*: Return a safe public message via `response.BadRequest` / `NotFound` / `Conflict` / `NewError` (helpers since v0.3.0; `NewError` since v0.1.0), keep internal causes in `Cause` (for 5xx logging) or log them with `requestctx.Logger(ctx)`.

### P1
- **Missing Huma error factories** *(Since v0.2.0)*: Using Huma without assigning **both** `huma.NewError = humatransport.NewError` and `huma.NewErrorWithContext = humatransport.NewErrorWithContext` once at startup before creating APIs or serving requests.
  - *Fix*: Set both factories during router/API initialization so Huma validation and framework errors use the standard `code`/`data`/`message` envelope and log 5xx causes.
- **Broken response envelope on business JSON endpoints**: Registering standard JSON business endpoints directly with `huma.Register` instead of `humatransport.Register` (or `humatransport.RegisterOutput` with `humatransport.Body[T]` when custom headers are needed), breaking the `{"code":...,"data":...,"message":...}` contract.
  - *Exception*: Raw non-JSON formats (XML, CSV, HTML, binary, streams, 204) intentionally use `humatransport.RegisterOutput` without a JSON envelope.
- **Missing or misordered HTTP middleware**: Failing to mount `httptransport.Middleware` before routes/handlers, losing `X-Request-ID` propagation, access logging, and panic recovery.
- **Missing HTTP server timeouts or graceful shutdown** *(Full 4-timeout convention since v0.2.1)*: Creating `http.Server` without all four positive timeouts (`ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`) or without graceful `server.Shutdown(ctx)` on stop.
  - *Streaming note*: Long-lived SSE/streaming handlers must clear or extend the write deadline inside the stream callback via `http.NewResponseController(w).SetWriteDeadline(...)`.
- **Unmapped domain/library client errors**: Allowing `pagination.ErrInvalidSort` *(v0.7.0)*, `httpclient.ErrUpstreamRequest` *(v0.6.0)*, or `httpclient.ErrUpstreamService` *(v0.6.0)* to bubble up unhandled as HTTP 500 instead of mapping them in the HTTP handler layer (`errors.Is` / `errors.As`).

### P2
- **Inconsistent 404/405 responses**: Router missing `httptransport.ErrorHandler(http.StatusNotFound)` and `httptransport.ErrorHandler(http.StatusMethodNotAllowed)`.
- **Undocumented operation errors**: Handler returns explicit `response.NotFound` / `Conflict` / `BadRequest` statuses not declared in either `huma.Operation.Errors` or `huma.Operation.Responses`. When custom error documentation is already defined in `Responses`, do not also list that status in `Errors` because `Errors` overrides `Responses`.

---

## 2. Logging & Request Correlation (`logging`, `requestctx`) — Since v0.1.0

### P1
- **Unstructured or uncorrelated request logging**: Using `fmt.Print*`, standard `log.Print*`, or non-context `slog.Info`/`Warn`/`Error` inside request paths instead of `*slog.Logger` with `InfoContext`/`WarnContext`/`ErrorContext` (from DI or `requestctx.Logger(ctx)`), dropping `request_id` and `service`.
- **Direct logging with unwrapped custom handler**: Passing a custom `*slog.Logger` (not built with `logging.New` or wrapped in `requestctx.NewLogHandler`) directly into services or `slog.SetDefault` drops `request_id` and `service`. Loggers obtained via `requestctx.Logger(ctx)` after `httptransport.Middleware` or `requestctx.WithLogger` are automatically wrapped and are valid.
- **Missing default logger setup when using package-level `slog.*Context`**: Calling `slog.InfoContext` without calling `slog.SetDefault(logger)` at startup (note: `logging.New` intentionally does not mutate the global default).

### P2
- **Background jobs missing context logger**: Background workers calling `httpclient.DoChecked` or shared services without attaching a logger via `requestctx.WithLogger` (and optionally a job ID via `requestctx.WithRequestID`) when no process default logger is set.

---

## 3. Configuration (`config`) — Since v0.1.0

### P1
- **Unvalidated configuration**: Application config struct does not implement `zconfig.Validator` (`Validate() error`) or skips validation for listen address, positive HTTP timeouts, and required external dependencies (such as `db.url`).
- **Silent env/YAML drift**: Reading raw `os.Getenv` scattered across business packages instead of explicit `zconfig.Options.EnvBindings` + typed struct decoding.

### P2
- **Hardcoded environment assumptions**: Defaulting to `develop` instead of letting `zodiac-core/config` default `APPLICATION_ENVIRONMENT` to `production`.

---

## 4. Upstream HTTP Calls (`httpclient`) — Since v0.6.0

### P0
- **Per-request HTTP connection pool creation**: Calling `httpclient.New(...)` (without a shared `WithTransport`) or constructing `&http.Client{Transport: &http.Transport{...}}` inside handlers or request methods creates a fresh connection pool per request, defeating TCP/TLS reuse and leaking idle sockets.
- **Unclosed response bodies**: Calling `httpclient.DoChecked` or `client.Do` without ensuring `resp.Body.Close()` runs on every code path after a successful (`err == nil`) response (either via `defer resp.Body.Close()` or explicit `resp.Body.Close()`, such as inside loops).
- **Logging raw `Cause` or sensitive URLs**: Logging `upstreamErr.Cause` directly (may contain query secrets, userinfo, or redirect URLs) instead of logging `upstreamErr` itself.

### P1
- **Bypassing `httpclient` for external HTTP calls**: Using `http.Get`, `http.Post`, `http.DefaultClient`, or a bare `&http.Client{}` directly in services, bypassing `X-Request-ID` propagation, default 30s timeout governance, and sanitized error classification.
- **Missing context propagation**: Sending an upstream request that does not carry the caller's `ctx` (neither created with `http.NewRequestWithContext(ctx, ...)` nor bound via `req.WithContext(ctx)`), breaking cancellation and `X-Request-ID` propagation.
- **Missing idle connection cleanup**: Long-lived shared `*http.Client` registered in Fx without `client.CloseIdleConnections()` in `OnStop`.

---

## 5. Redis Caching (`cache`) — Since v0.5.0

### P0
- **Authorization inside cache loader or unsafe key sharing**: Performing per-caller permission checks inside the `cache.Get` loader, or sharing one prefix/key across callers with different visibility (such as admin vs. public views). Permission checks must run outside the loader on every request.
- **Key collision across tenants**: Omitting tenant/namespace parts from keys or joining untrusted parts containing `:` without encoding.

### P1
- **Missing or premature cache invalidation on writes**: Updating or deleting a cached record without calling `cache.Delete` for all affected keys/prefixes after the DB write commits, or calling `cache.Delete` inside an uncommitted transaction before commit.
- **Missing negative-cache invalidation on create / key rename**: Using `cache.WithNotFound` but forgetting to call `cache.Delete` after creating a record or updating a key field (both old and new keys must be deleted).
- **Using outer request context or transaction inside `Get` loader**: Ignoring the loader's `loadCtx` parameter or capturing a request-scoped DB transaction/resource that closes when the initiating request ends (shared loads can outlive the first caller).
- **Per-request `cache.New` instantiation**: Constructing `cache.New` per request instead of reusing one `*cache.Cache[T]` instance across requests (defeats in-process single-flight coalescing).
- **ReadOnly Redis Cluster client**: Passing a Redis Cluster client with `ReadOnly`, `RouteByLatency`, or `RouteRandomly` enabled to `cache.New` (rejected by `cache.New` because replicas can serve stale reads after invalidation).

### P2
- **Missing `ContextTimeoutEnabled: true` or logger**: Redis client configured without `ContextTimeoutEnabled: true`, or `cache.New` created without `cache.WithLogger(logger)` in production services where silent write/cleanup failures would go unnoticed.
- **Missing `context.WithoutCancel` on post-commit `Delete`**: Calling `cache.Delete(ctx, key)` directly with the client request `ctx` so a client disconnect right after DB commit cancels invalidation.

---

## 6. Pagination, Sorting & Models (`pagination`, `pagination/gorm`, `model`)

### P0
- **Unsanitized dynamic sort input** *(GORM sorting since v0.7.0)*: Interpolating client `sort` query parameters directly into `db.Order(...)` instead of using `gormpage.ApplySort` (or `pagination.ResolveSort` with a strict column whitelist).

### P1
- **Unstable pagination order** *(pagination since v0.4.0; `pagination/gorm` since v0.7.0)*: Executing `gormpage.Paginate` or `gormpage.PaginateCursor` without a deterministic total order ending in a unique tie-breaker (such as `id`)—whether provided via `.Order(...)`, `gormpage.ApplySort` defaults, or `ORDER BY` in `db.Raw`—causing duplicate or skipped rows across pages.
- **Missing or non-exclusive cursor boundary** *(Since v0.7.0)*: Calling `gormpage.PaginateCursor` without applying the incoming cursor parameter as an exclusive boundary condition (`<` or `>` matching the sort direction, including tuple comparisons for compound cursors), causing the endpoint to repeat the first page or duplicate the boundary row.
- **Non-repeatable or mutating `Scopes` in paginated queries** *(Since v0.7.0)*: Passing GORM `Scopes` that set `Limit`, `Offset`, `Order`, `Raw`, `FOR UPDATE`, or perform side-effecting DB queries into `Paginate` / `PaginateCursor` / `ApplySort` (GORM runs pending scopes per statement; use scopes only for repeatable filter conditions).
- **Manual offset arithmetic without overflow/empty checks** *(Since v0.7.0)*: Hand-rolling `(page - 1) * size` instead of using `gormpage.Paginate` or `params.Offset(total)` and `pagination.NewPage`.
- **Missing `explode` tag on custom sort params** *(Since v0.7.0)*: Declaring `Sort []string` with `query:"sort"` instead of embedding `pagination.SortParams` (`query:"sort,explode"`), which causes Huma v2 to drop repeated `&sort=...` query parameters.

### P2
- **Expensive `ORDER BY` in `db.Raw` with `Paginate`** *(Since v0.7.0)*: Using `gormpage.Paginate` on large `db.Raw` result sets containing `ORDER BY` (the `ORDER BY` runs inside `SELECT COUNT(*)` and forces a full sort). Prefer `gormpage.PaginateCursor`, or run a separate count query without `ORDER BY` and use `params.Offset(total)`.
- **Non-UTC timestamps** *(Since v0.4.0)*: Writing DB timestamps without a UTC `NowFunc` on GORM, or returning `model.Timestamps` fields without converting to UTC.

---

## 7. Go Engineering Baseline

### P1
- `go test -race -json ./...` fails to build, fails a test, or detects data races (report any skipped integration tests separately; environment-blocked runs are not failures).

### P2
- `gofmt -l .` produces unformatted files.
- `go vet ./...` reports warnings or errors.
- `go mod tidy -diff` reports dependency drift.
