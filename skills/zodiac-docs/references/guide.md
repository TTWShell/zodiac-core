# ZodiacCore Go source guide

Paths are relative to the resolved ZodiacCore module. Read the relevant guide
section, then verify signatures and behavior in the package and its focused
`*_test.go` files. Older releases may lack some paths. Search that release for
the symbol before concluding it is unavailable.

| Task | User guide | Source or examples |
|---|---|---|
| Create a service or use the CLI | `docs/getting-started.md`, `docs/cli.md` | `internal/cli/`, `internal/scaffold/templates/` |
| Wire an existing service | `docs/existing-application.md` | `transport/http/`, `transport/huma/`, `internal/scaffold/templates/internal/httpserver/` |
| Add an endpoint, map errors or return custom output | `docs/http.md` | `response/`, `transport/huma/`, `internal/scaffold/templates/internal/user/` |
| Paginate, sort or handle timestamps | `docs/http.md` | `pagination/`, `pagination/gorm/`, `model/`, `internal/scaffold/templates/internal/database/` |
| Run or add SQL migrations | `docs/cli.md`, `docs/getting-started.md` | `internal/scaffold/templates/migrations/`, `internal/scaffold/templates/README.md.tmpl` |
| Configure a service | `docs/configuration.md` | `config/`, `internal/scaffold/templates/internal/config/` |
| Correlate logs and requests | `docs/logging.md` | `logging/`, `requestctx/`, `transport/http/` |
| Call another service | `docs/httpclient.md` | `httpclient/` |
| Cache reads or invalidate writes | `docs/cache.md` | `cache/` |
| Handle WebSockets | `docs/websockets.md` | `examples/websocket/`, `transport/huma/` |
| Compare releases | `CHANGELOG.md` | The affected packages and templates in each release |

For questions, lead with the answer and cite the version and the few files
that establish it. Flag any difference between documentation and implementation.
Use code and tests to settle runtime behavior.

For code changes, inspect a nearby feature and the application's wiring.
Use the project's module path and conventions. Templates illustrate one layout.
Keep the existing architecture and dependency version unless asked to change
them. Run focused tests and report what ran and what was skipped.
