// Package httpclient provides standard net/http clients with request ID
// propagation, timeout defaults, and upstream error classification.
package httpclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/TTWShell/zodiac-core/requestctx"
)

const (
	defaultTimeout             = 30 * time.Second
	defaultHeaderName          = "X-Request-ID"
	defaultMaxIdleConnsPerHost = 100
	maxDrainBytes              = 64 << 10
)

// Option configures an [*http.Client] created by [New].
type Option func(*options)

type options struct {
	timeout    time.Duration
	transport  http.RoundTripper
	headerName string
}

// WithTimeout sets the overall client timeout. Default is 30s.
// Pass 0 to disable the client-level timeout and rely on request context deadlines.
// Negative values are ignored.
func WithTimeout(d time.Duration) Option {
	return func(o *options) {
		if d < 0 {
			return
		}
		o.timeout = d
	}
}

// WithTransport sets the underlying [http.RoundTripper] wrapped by the client.
// When omitted or nil, [New] clones [http.DefaultTransport] with a higher
// MaxIdleConnsPerHost for connection reuse.
func WithTransport(rt http.RoundTripper) Option {
	return func(o *options) {
		o.transport = rt
	}
}

// WithHeaderName sets the header used to propagate the request ID from context.
// The default is "X-Request-ID". Pass an empty string to disable automatic injection.
func WithHeaderName(name string) Option {
	return func(o *options) {
		o.headerName = name
	}
}

// New creates a standard [*http.Client] with request ID propagation and a
// 30-second default timeout. Reuse one client across requests.
func New(opts ...Option) *http.Client {
	cfg := options{
		timeout:    defaultTimeout,
		headerName: defaultHeaderName,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	base := cfg.transport
	if base == nil {
		base = defaultTransport()
	}

	return &http.Client{
		Timeout: cfg.timeout,
		Transport: &transport{
			base:       base,
			headerName: cfg.headerName,
		},
	}
}

// DoChecked executes req using client and classifies upstream failures for the
// named service.
//
// DoChecked takes ownership of req.Body even when the request is already canceled.
// For 2xx responses, the caller is responsible for reading and closing resp.Body.
// For non-2xx responses, DoChecked closes the body, logs a structured warning,
// and returns an [*Error] wrapping [ErrUpstreamRequest]
// (for 400 and 422) or [ErrUpstreamService] (for all other non-2xx statuses).
//
// Network failures and timeouts are classified as [ErrUpstreamService]. If the
// request context was canceled by the caller, or had already expired before the
// call began, DoChecked returns the context error unchanged.
func DoChecked(client *http.Client, req *http.Request, service string) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("httpclient: request is required")
	}
	ctx := req.Context()
	err := ctx.Err()
	if client == nil {
		err = errors.New("httpclient: client is required")
	}
	if err != nil {
		// The transport takes ownership only once we call Do.
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}

	start := time.Now()
	resp, last, err := doWithRedirects(*client, req)
	if err == nil && resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return resp, nil
	}
	if err != nil && isCallerCanceled(ctx, err) {
		return nil, ctx.Err()
	}
	if err == nil {
		closeFailedResponse(resp)
	}

	latencyMs := float64(time.Since(start)) / float64(time.Millisecond)
	if service == "" && last.URL != nil {
		service = last.URL.Host
	}
	method := last.Method
	if method == "" {
		method = http.MethodGet
	}
	cleanURL := sanitizeURL(last.URL)
	logger := requestctx.Logger(ctx)
	if err != nil {
		uerr := &Error{
			Kind:    ErrUpstreamService,
			Service: service,
			Method:  method,
			URL:     cleanURL,
			Cause:   err,
		}
		logger.WarnContext(ctx, "Upstream HTTP request failed",
			"upstream", service,
			"method", method,
			"url", cleanURL,
			"kind", uerr.Kind.Error(),
			"latency_ms", latencyMs,
			"error", sanitizeCause(err),
		)
		return nil, uerr
	}

	uerr := &Error{
		Kind:       classifyStatus(resp.StatusCode),
		Service:    service,
		Method:     method,
		URL:        cleanURL,
		StatusCode: resp.StatusCode,
	}
	logger.WarnContext(ctx, "Upstream HTTP error",
		"upstream", service,
		"method", method,
		"url", cleanURL,
		"status", resp.StatusCode,
		"kind", uerr.Kind.Error(),
		"latency_ms", latencyMs,
	)
	return nil, uerr
}

// A failed redirect can leave us without a response, and url.Error.Op uses
// the original method. Track the last attempted request on a per-call copy
// of the client, sharing the original connection pool and redirect policy.
func doWithRedirects(client http.Client, req *http.Request) (*http.Response, *http.Request, error) {
	last := req
	check := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if check != nil {
			if err := check(next, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			// Match net/http's default redirect limit.
			return errors.New("stopped after 10 redirects")
		}
		last = next
		return nil
	}
	resp, err := client.Do(req)
	if resp != nil && resp.Request != nil {
		last = resp.Request
	}
	return resp, last, err
}

type transport struct {
	base       http.RoundTripper
	headerName string
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.headerName != "" {
		req = withRequestID(req, t.headerName)
	}
	return t.base.RoundTrip(req)
}

func withRequestID(req *http.Request, name string) *http.Request {
	if id := requestctx.RequestID(req.Context()); id != "" && !hasHeader(req.Header, name) {
		// Shallow-copy req and clone only Header so streaming req.Trailer
		// updates made while reading req.Body remain visible to the transport.
		cloned := *req
		cloned.Header = req.Header.Clone()
		if cloned.Header == nil {
			cloned.Header = make(http.Header)
		}
		cloned.Header.Set(name, id)
		return &cloned
	}
	return req
}

// Header.Get only matches canonical keys. Header literals may use other spellings.
func hasHeader(h http.Header, name string) bool {
	for key := range h {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

func (t *transport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t *transport) Unwrap() http.RoundTripper {
	return t.base
}

func defaultTransport() http.RoundTripper {
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		cloned := dt.Clone()
		if cloned.MaxIdleConnsPerHost < defaultMaxIdleConnsPerHost {
			cloned.MaxIdleConnsPerHost = defaultMaxIdleConnsPerHost
		}
		return cloned
	}
	return http.DefaultTransport
}

func isCallerCanceled(ctx context.Context, err error) bool {
	if !errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	cause := context.Cause(ctx)
	return cause != nil && errors.Is(err, cause)
}

func closeFailedResponse(resp *http.Response) {
	if resp.Body == nil {
		return
	}
	defer resp.Body.Close()
	// Skip draining when the connection will not be reused or holds a live upgraded stream.
	if resp.StatusCode == http.StatusSwitchingProtocols || resp.Close || resp.ContentLength > maxDrainBytes {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))
}
