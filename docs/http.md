# Add a business endpoint

Add `GET /tickets/{id}` to the `myapp` project from
[Create a service](getting-started.md). A client will receive a ticket, a 404 when
it does not exist, or a validation error when its ID is invalid.

First, follow [Add a business setting](configuration.md#add-a-business-setting)
to define `cfg.Support.Team`, add its YAML value, and bind `MYAPP_SUPPORT_TEAM`.

## Write the ticket service and route

Create `internal/tickets/tickets.go` with the following contents. This service
holds a single in-memory ticket without importing HTTP or router packages.

```go
package tickets

import (
    "context"
    "errors"
    "log/slog"
)

var ErrNotFound = errors.New("ticket not found")

type Ticket struct {
    ID    int    `json:"id"`
    Title string `json:"title"`
    Team  string `json:"team"`
}

type Service struct {
    logger  *slog.Logger
    tickets map[int]Ticket
}

func NewService(team string, logger *slog.Logger) *Service {
    return &Service{
        logger: logger,
        tickets: map[int]Ticket{
            1: {ID: 1, Title: "Cannot sign in", Team: team},
        },
    }
}

func (s *Service) Get(ctx context.Context, id int) (*Ticket, error) {
    ticket, ok := s.tickets[id]
    if !ok {
        return nil, ErrNotFound
    }
    s.logger.InfoContext(ctx, "Ticket retrieved", "ticket_id", id)
    return &ticket, nil
}
```

Create `internal/tickets/ticketshttp/http.go` to expose the service over HTTP:

```go
package ticketshttp

import (
    "context"
    "errors"
    "net/http"

    "github.com/danielgtaylor/huma/v2"
    "go.uber.org/fx"

    "github.com/TTWShell/zodiac-core/response"
    humatransport "github.com/TTWShell/zodiac-core/transport/huma"

    "example.com/myapp/internal/tickets"
)

var Module = fx.Module("tickets-http", fx.Invoke(Register))

type GetInput struct {
    ID int `path:"id" minimum:"1"`
}

func Register(api huma.API, service *tickets.Service) {
    humatransport.Register(api, huma.Operation{
        OperationID: "get-ticket",
        Method:      http.MethodGet,
        Path:        "/tickets/{id}",
        Summary:     "Get a ticket",
        Errors:      []int{http.StatusNotFound},
    }, func(ctx context.Context, input *GetInput) (*tickets.Ticket, error) {
        ticket, err := service.Get(ctx, input.ID)
        if errors.Is(err, tickets.ErrNotFound) {
            return nil, response.NotFound("Ticket not found")
        }
        return ticket, err
    })
}
```

The handler returns business data. `Register` supplies the response envelope and
exposes the input and output types in OpenAPI.

## Connect the service to your application

Create `internal/tickets/module.go`:

```go
package tickets

import (
    "log/slog"

    "go.uber.org/fx"

    "example.com/myapp/internal/config"
)

func newService(cfg *config.Config, logger *slog.Logger) *Service {
    return NewService(cfg.Support.Team, logger)
}

var Module = fx.Module("tickets",
    fx.Provide(newService),
)
```

In `internal/app/app.go`, add these imports:

```go
"example.com/myapp/internal/tickets"
"example.com/myapp/internal/tickets/ticketshttp"
```

Add `tickets.Module` and `ticketshttp.Module` inside the existing `fx.New(...)`
call, keeping its current options:

```go
tickets.Module,
ticketshttp.Module,
```

## Try the endpoint

Start the application from its project directory:

```sh
APPLICATION_ENVIRONMENT=develop MYAPP_SUPPORT_TEAM=priority go run ./cmd/myapp serve
```

Request the sample ticket:

```sh
curl -i http://127.0.0.1:8080/tickets/1
```

HTTP 200:

```json
{"code":0,"data":{"id":1,"title":"Cannot sign in","team":"priority"},"message":"Success"}
```

Request a ticket that does not exist:

```sh
curl -i http://127.0.0.1:8080/tickets/2
```

HTTP 404:

```json
{"code":404,"data":null,"message":"Ticket not found"}
```

Request `/tickets/0` to receive HTTP 422:

```json
{"code":422,"data":{"errors":[{"message":"expected number >= 1","location":"path.id","value":0}]},"message":"validation failed"}
```

Visit <http://127.0.0.1:8080/docs> to see and call the new operation.

The successful request also emits a `Ticket retrieved` log with `ticket_id` and
`request_id`. Compare the latter with the response's `X-Request-ID` header.
See [logging](logging.md) for recording additional business events.

## Paginate a list

Use [page numbers](#page-numbers) when clients need a total or want to jump
to a specific page. Use [cursor pagination](#cursor-pagination) for feeds
and other lists that clients read in sequence.

```go
import (
    "github.com/TTWShell/zodiac-core/pagination"
    gormpage "github.com/TTWShell/zodiac-core/pagination/gorm"
)
```

For either style, apply access filters and choose a stable order. Leave
pagination to the helper. If you use GORM scopes, apply repeatable filters
to the supplied `db` and return that query.

### Page numbers

Request the first page of users from the generated service.

```sh
curl 'http://127.0.0.1:8080/users?page=1&size=20'
```

An empty `users` table returns this page.

```json
{"code":0,"data":{"items":[],"total":0,"page":1,"size":20},"message":"Success"}
```

Use `pagination.Params` as the handler input and pass it to your service.
The default is page 1 with 20 items, up to 100 per page.

```go
func (s *Service) List(ctx context.Context, params pagination.Params) (pagination.Page[User], error) {
    query := s.db.WithContext(ctx).Model(&User{}).Order("id ASC")
    return gormpage.Paginate[User](query, params)
}
```

`total` is the number of matching result rows across all pages. For a grouped
query, it is the number of matching groups. A page beyond the end of the
list returns `items: []`. If `total` and `items` must reflect the same snapshot,
pass a query built on a transaction with the appropriate isolation level.

### Cursor pagination

Embed `pagination.SizeParams` and add a `cursor` parameter. This example uses
messages with a unique positive sequence number per channel.

```go
type ListMessagesInput struct {
    pagination.SizeParams
    Cursor int64 `query:"cursor" minimum:"1"`
}
```

Keep the same filters and order on every request. For newest messages first,
select sequence numbers below the supplied cursor. Pass a function that
returns a message's sequence number.

```go
query := s.db.WithContext(ctx).Model(&Message{}).
    Where("channel_id = ?", channelID).
    Order("seq DESC")
if input.Cursor > 0 {
    query = query.Where("seq < ?", input.Cursor)
}
return gormpage.PaginateCursor(query, input.Size, func(m Message) int64 {
    return m.Seq
})
```

1. Start with `GET /messages?size=20`, omitting `cursor`.
2. While `data.has_more` is `true`, pass `data.next_cursor` as `cursor` on the
   next request. For example, if the cursor is `81`, request
   `GET /messages?size=20&cursor=81`.
3. Stop when `data.has_more` is `false`. The final `data.next_cursor` is `null`.

If several rows can share the same sort value, add a unique tie-breaker.
For `created_at DESC, id DESC`, encode both values in a string cursor. Decode
it on the next request and apply `Where("(created_at, id) < (?, ?)", createdAt, id)`.

### Raw SQL

Pass `db.Raw(...)` to either pagination helper with a single read-only
`SELECT` or `WITH ... SELECT`. Include the filters, ordering and any cursor
condition in the SQL. Leave out pagination and row locks.

`Paginate` counts raw SQL by wrapping it as-is in `SELECT COUNT(*)`, so an
`ORDER BY` in raw SQL also runs during counting. For large result sets, prefer
`PaginateCursor`, or run a separate count query without `ORDER BY` and use
`params.Offset(total)` to fetch the page.

### Dynamic sorting

To extend a list endpoint with dynamic sorting, embed `pagination.SortParams`
in the handler input.

```go
type ListUsersInput struct {
    pagination.Params
    pagination.SortParams
}
```

Clients pass repeated `sort` query parameters such as
`GET /users?page=1&size=20&sort=name:asc&sort=created_at:desc`. In the service,
map public fields to columns and include a unique tie-breaker.

```go
allowed := map[string]string{
    "id":         "id",
    "name":       "name",
    "created_at": "created_at",
}

query := s.db.WithContext(ctx).Model(&User{})
query, err := gormpage.ApplySort(query, input.Sort, allowed,
    pagination.SortField{Field: "id", Direction: pagination.SortAsc},
)
if err != nil {
    return pagination.Page[User]{}, err
}
return gormpage.Paginate[User](query, input.Params)
```

Prefer `sort=name:asc` and `sort=name:desc` for new endpoints, repeating
`sort` for multi-column ordering. Omitting the direction (`sort=name`) sorts
ascending, and `-field` (such as `sort=-name`) is also accepted as descending
shorthand. In this example, `sort=name` orders users by name and then by ID.
In the handler, map `errors.Is(err, pagination.ErrInvalidSort)` to HTTP 400.
Use `ApplySort` with GORM queries only. For `db.Raw`, specify the order in SQL.

## Return other results

| What the endpoint needs | What to use |
|---|---|
| Business data with the standard envelope | `humatransport.Register` |
| HTTP 201 after creating a resource | `Register` with `DefaultStatus: http.StatusCreated` |
| A public business failure | Return `response.NotFound(message)` or `response.NewError(status, message)` |
| Response headers or a custom body | `humatransport.RegisterOutput` |
| A stream or HTTP 204 with no body | `RegisterOutput` with Huma's corresponding output type |

A nil result from `Register` is returned as `data: null` within the envelope.
Creation responses use business code `201` and message `Created`. Other successful
`Register` responses use code `0` and message `Success`.

Business error codes default to the HTTP status. Set the returned error's `Code`
and `Data` fields if clients need an application-specific code or public details.

Return domain errors from services and map them in HTTP handlers with `errors.Is`,
as in the ticket example. These helpers return `*response.Error`:

| Helper | HTTP status |
|---|---|
| `response.BadRequest(message)` | 400 |
| `response.Unauthorized(message)` | 401 |
| `response.Forbidden(message)` | 403 |
| `response.NotFound(message)` | 404 |
| `response.Conflict(message)` | 409 |
| `response.UnprocessableEntity(message)` | 422 |

An empty message uses the HTTP status text. Use `response.NewError(status, message)`
for other statuses. For example, a handler can return HTTP 409 with business code 1001:

```go
err := response.Conflict("Username already exists")
err.Code = 1001
err.Data = map[string]string{"field": "username"}
return nil, err
```

Huma errors use the same envelope and retain their HTTP status and explicit
message. Client error details appear in `data.errors`; without details, `data`
is null. For 5xx errors, causes are logged instead of included in the response.
Unexpected handler errors return a generic HTTP 500 response.

Declare error statuses in the operation's `Errors` field. Use `Responses` for
custom response documentation; an entry in `Errors` overrides `Responses` for
the same status.

To combine a header with a Zodiac envelope using `RegisterOutput`, declare:

```go
type TicketOutput struct {
    ETag string `header:"ETag"`
    Body humatransport.Body[tickets.Ticket]
}
```

Return `&TicketOutput{ETag: etag, Body: humatransport.Body[tickets.Ticket](response.OK(ticket))}`
from its handler, where `ticket` is a `tickets.Ticket` value. See
[Huma response outputs](https://huma.rocks/features/response-outputs/) for streaming
and empty responses, and the
[registration API reference](https://pkg.go.dev/github.com/TTWShell/zodiac-core/transport/huma)
for complete signatures.

For long-lived streams, clear the server's write deadline at the start of the
`huma.StreamResponse.Body` callback, before writing headers or data. With the
Chi adapter, use these imports:

```go
import (
    "net/http"
    "time"

    "github.com/danielgtaylor/huma/v2/adapters/humachi"
    httptransport "github.com/TTWShell/zodiac-core/transport/http"
)
```

```go
r, w := humachi.Unwrap(ctx)
if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
    httptransport.ErrorHandler(http.StatusInternalServerError)(w, r)
    return
}
```

Use a future deadline instead of `time.Time{}` to set a per-request limit.
An already expired deadline cannot be extended; see
[`SetWriteDeadline`](https://pkg.go.dev/net/http#ResponseController.SetWriteDeadline).

## Return XML or other formats

Use `RegisterOutput` with a `Content-Type` header and a `[]byte` body to send XML,
HTML, CSV, or binary data. The bytes are sent as-is, without a JSON envelope.

To add an XML export to the ticket example, import `encoding/xml` in
`internal/tickets/ticketshttp/http.go` and add these types:

```go
type ticketXML struct {
    XMLName xml.Name `xml:"ticket"`
    ID      int      `xml:"id"`
    Title   string   `xml:"title"`
    Team    string   `xml:"team"`
}

type xmlOutput struct {
    ContentType string `header:"Content-Type"`
    Body        []byte
}
```

Add this registration inside the existing `Register` function:

```go
humatransport.RegisterOutput(api, huma.Operation{
    OperationID: "export-ticket-xml",
    Method:      http.MethodGet,
    Path:        "/tickets/{id}/xml",
    Errors:      []int{http.StatusNotFound},
    Responses: map[string]*huma.Response{
        "200": {
            Description: "Ticket as XML",
            Content: map[string]*huma.MediaType{
                "application/xml": {Schema: &huma.Schema{Type: "string"}},
            },
        },
    },
}, func(ctx context.Context, input *GetInput) (*xmlOutput, error) {
    ticket, err := service.Get(ctx, input.ID)
    if errors.Is(err, tickets.ErrNotFound) {
        return nil, response.NotFound("Ticket not found")
    }
    if err != nil {
        return nil, err
    }
    body, err := xml.Marshal(ticketXML{
        ID: ticket.ID, Title: ticket.Title, Team: ticket.Team,
    })
    if err != nil {
        return nil, err
    }
    return &xmlOutput{ContentType: "application/xml", Body: body}, nil
})
```

Restart the service and request the export:

```sh
curl -i http://127.0.0.1:8080/tickets/1/xml
```

The response has HTTP 200 and `Content-Type: application/xml`:

```xml
<ticket><id>1</id><title>Cannot sign in</title><team>priority</team></ticket>
```

The handler selects the format by writing those bytes. Sending
`Accept: application/xml` to the JSON ticket endpoint does not change its
response. With the default API configuration, a missing ticket or invalid ID
still returns the Zodiac JSON error envelope.

For other formats, use the same output shape with the corresponding bytes and
content type, such as `text/html`, `text/csv`, or `application/octet-stream`.
Declare that media type in `Responses` so OpenAPI describes the response clients
actually receive.

If an endpoint also accepts XML, name that media type on the raw body and decode
it in the handler:

```go
type xmlInput struct {
    RawBody []byte `contentType:"application/xml"`
}
```

Decode `RawBody` with `xml.Unmarshal` and validate the result in the handler.
Huma does not validate that XML. Return
`response.NewError(http.StatusBadRequest, "invalid XML")` for malformed XML.
Without the `contentType` tag, OpenAPI describes the request as
`application/octet-stream`.
