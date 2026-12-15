# Call an upstream HTTP service

Use `github.com/TTWShell/zodiac-core/httpclient` to build a standard
`*http.Client` with request ID propagation, a default timeout, and consistent
upstream error classification.

## Create and share one client

Create the client once at startup and reuse it across requests so TCP and TLS
connections stay pooled. `httpclient.New` returns a standard `*http.Client`, so
it works with both `httpclient.DoChecked` and third-party SDKs.

```go
client := httpclient.New(
    httpclient.WithTimeout(5 * time.Second),
)
```

In a service using Fx, provide `*http.Client` in an application module and
close idle connections on shutdown:

```go
package upstream

import (
    "context"
    "net/http"
    "time"

    "go.uber.org/fx"

    "github.com/TTWShell/zodiac-core/httpclient"
)

func NewClient(lc fx.Lifecycle) *http.Client {
    client := httpclient.New(
        httpclient.WithTimeout(5 * time.Second),
    )
    lc.Append(fx.Hook{
        OnStop: func(context.Context) error {
            client.CloseIdleConnections()
            return nil
        },
    })
    return client
}

var Module = fx.Module("upstream",
    fx.Provide(NewClient),
)
```

### Options

| Option | Default | What it controls |
|---|---|---|
| `WithTimeout(d)` | `30s` | Overall client timeout. Pass `0` to rely on per-request context deadlines; negative values are ignored |
| `WithTransport(rt)` | Cloned `http.DefaultTransport` (`MaxIdleConnsPerHost: 100`) | Base `http.RoundTripper` wrapped for request ID propagation |
| `WithHeaderName(name)` | `"X-Request-ID"` | Outgoing header for the context request ID. Pass `""` to disable automatic injection |

`DoChecked` logs upstream warnings through `requestctx.Logger(ctx)`, which
automatically includes `request_id` and `service` inside HTTP handlers and
falls back to `slog.Default()` outside a request. For background jobs that do
not set the process default logger, attach a logger with `requestctx.WithLogger`.

## Make requests with `DoChecked`

Pass the incoming request context so cancellation reaches the upstream call.
The client copies the context request ID into `X-Request-ID` unless you set
that header explicitly. The ID follows redirects, including redirects to
another host.

`DoChecked` takes ownership of the request body, even if the context has
already expired. For a 2xx response, read and close `resp.Body` yourself.
Handle any subsequent read timeout or decoding error at the call site.

```go
func (s *Service) FetchRepo(ctx context.Context, owner, repo string) (*Repo, error) {
    url := fmt.Sprintf("https://api.github.com/repos/%s/%s", owner, repo)
    req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
    if err != nil {
        return nil, err
    }

    resp, err := httpclient.DoChecked(s.client, req, "github")
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()

    var out Repo
    if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
        return nil, err
    }
    return &out, nil
}
```

When a business flow needs to inspect non-2xx status codes or response bodies
directly, call `s.client.Do(req)` instead. It still propagates `X-Request-ID`
and enforces the configured timeout.

## Handle upstream errors

`DoChecked` reads up to 64 KiB from failed responses before closing the body
to allow connection reuse. It closes a `101 Switching Protocols` connection, a
`Connection: close` response, or a response with `Content-Length` above 64 KiB
immediately without reading.

After redirects, the error and warning identify the last attempted method
and URL. Pass a stable service name such as `"github"`, or pass `""` to use
the last request's host. Error messages and warnings omit URL credentials,
query strings, response bodies, and raw transport error text. The original
cause is available through `errors.Is` and `errors.As` and may contain
sensitive information.

| Upstream outcome | Returned error |
|---|---|
| `2xx` | `nil` (caller closes `resp.Body`) |
| `400`, `422` | `*httpclient.Error` matching `httpclient.ErrUpstreamRequest` |
| Other non-`2xx` | `*httpclient.Error` matching `httpclient.ErrUpstreamService` |
| Network error or timeout while waiting for response headers | `*httpclient.Error` matching `httpclient.ErrUpstreamService` and wrapping the transport error |
| Caller context canceled (or already expired before the call) | Original context error, without upstream error logging |

Use `errors.Is` for coarse classification and `errors.As` when you need the
upstream status code or service name. Map upstream errors to public API
responses in the HTTP handler layer rather than exposing upstream response
bodies:

```go
repo, err := service.FetchRepo(ctx, input.Owner, input.Repo)
if err != nil {
    var upstreamErr *httpclient.Error
    if errors.As(err, &upstreamErr) && upstreamErr.StatusCode == http.StatusNotFound {
        return nil, response.NotFound("Repository not found")
    }
    if errors.Is(err, httpclient.ErrUpstreamRequest) {
        return nil, response.BadRequest("Invalid upstream request")
    }
    if errors.Is(err, httpclient.ErrUpstreamService) {
        return nil, response.NewError(http.StatusBadGateway, "Upstream service unavailable")
    }
    return nil, err
}
```

If you need compatibility with ZodiacCore-Py's mapping, you can map both
`ErrUpstreamRequest` and `ErrUpstreamService` to `response.BadRequest` in your
handler layer.
