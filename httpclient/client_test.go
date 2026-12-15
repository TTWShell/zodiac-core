package httpclient_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TTWShell/zodiac-core/httpclient"
	"github.com/TTWShell/zodiac-core/requestctx"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type closeableTransport struct {
	roundTripFunc
	closed atomic.Int32
}

func (t *closeableTransport) CloseIdleConnections() {
	t.closed.Add(1)
}

type trackingBody struct {
	data   []byte
	offset int
	readN  int
	closed bool
}

func (b *trackingBody) Read(p []byte) (int, error) {
	if b.offset >= len(b.data) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.offset:])
	b.offset += n
	b.readN += n
	return n, nil
}

func (b *trackingBody) Close() error {
	b.closed = true
	return nil
}

func TestNewDefaultsAndOptions(t *testing.T) {
	origMaxIdle := http.DefaultTransport.(*http.Transport).MaxIdleConnsPerHost

	c := httpclient.New()
	if c.Timeout != 30*time.Second {
		t.Fatalf("default timeout = %v, want 30s", c.Timeout)
	}
	if http.DefaultTransport.(*http.Transport).MaxIdleConnsPerHost != origMaxIdle {
		t.Fatal("New mutated global http.DefaultTransport")
	}

	cZero := httpclient.New(httpclient.WithTimeout(0))
	if cZero.Timeout != 0 {
		t.Fatalf("WithTimeout(0) = %v, want 0", cZero.Timeout)
	}

	cNeg := httpclient.New(httpclient.WithTimeout(-time.Second), nil)
	if cNeg.Timeout != 30*time.Second {
		t.Fatalf("negative timeout = %v, want default 30s", cNeg.Timeout)
	}

	cCustom := httpclient.New(httpclient.WithTimeout(5 * time.Second))
	if cCustom.Timeout != 5*time.Second {
		t.Fatalf("custom timeout = %v, want 5s", cCustom.Timeout)
	}

	base := &closeableTransport{
		roundTripFunc: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		},
	}
	cClose := httpclient.New(httpclient.WithTransport(base))
	cClose.CloseIdleConnections()
	if base.closed.Load() != 1 {
		t.Fatalf("CloseIdleConnections forwarded %d times, want 1", base.closed.Load())
	}
}

func TestRequestIDPropagation(t *testing.T) {
	t.Run("propagates request ID without mutating original request", func(t *testing.T) {
		var gotHeader string
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotHeader = req.Header.Get("X-Request-ID")
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})))

		ctx := requestctx.WithRequestID(t.Context(), "req-123")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/users", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		if gotHeader != "req-123" {
			t.Fatalf("upstream got X-Request-ID = %q, want %q", gotHeader, "req-123")
		}
		if req.Header.Get("X-Request-ID") != "" {
			t.Fatalf("original request was mutated: %q", req.Header.Get("X-Request-ID"))
		}
	})

	t.Run("does not overwrite explicit request ID header", func(t *testing.T) {
		var gotHeader string
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotHeader = req.Header.Get("X-Request-ID")
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})))

		ctx := requestctx.WithRequestID(t.Context(), "ctx-id")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/users", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Request-ID", "explicit-id")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		if gotHeader != "explicit-id" {
			t.Fatalf("got %q, want %q", gotHeader, "explicit-id")
		}
	})

	t.Run("supports custom header name and disabling propagation", func(t *testing.T) {
		var gotCustom string
		customClient := httpclient.New(
			httpclient.WithHeaderName("X-Trace-ID"),
			httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotCustom = req.Header.Get("X-Trace-ID")
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			})),
		)
		ctx := requestctx.WithRequestID(t.Context(), "req-456")
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/a", nil)
		resp, err := customClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if gotCustom != "req-456" {
			t.Fatalf("custom header = %q, want %q", gotCustom, "req-456")
		}

		var gotDisabled string
		disabledClient := httpclient.New(
			httpclient.WithHeaderName(""),
			httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotDisabled = req.Header.Get("X-Request-ID")
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			})),
		)
		req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/zen", nil)
		resp2, err := disabledClient.Do(req2)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp2.Body.Close()
		if gotDisabled != "" {
			t.Fatalf("expected header disabled, got %q", gotDisabled)
		}
	})

	t.Run("preserves streaming request trailers written while reading body", func(t *testing.T) {
		var gotTrailer string
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if _, err := io.ReadAll(req.Body); err != nil {
				return nil, err
			}
			gotTrailer = req.Trailer.Get("X-Checksum")
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})))

		ctx := requestctx.WithRequestID(t.Context(), "req-trailer")
		trailer := http.Header{"X-Checksum": nil}
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write([]byte("payload"))
			trailer.Set("X-Checksum", "sha256:abc")
			_ = pw.Close()
		}()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.example.com/upload", pr)
		if err != nil {
			t.Fatal(err)
		}
		req.Trailer = trailer
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()

		if gotTrailer != "sha256:abc" {
			t.Fatalf("trailer X-Checksum = %q, want %q", gotTrailer, "sha256:abc")
		}
	})
}

func TestRedirectRequestID(t *testing.T) {
	const header = "X-Trace-ID"
	for _, tc := range []struct {
		name, explicit, want string
	}{
		{"from context", "", "from-ctx"},
		{"explicit header", "chosen", "chosen"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if got := req.Header.Get(header); got != tc.want {
					t.Errorf("%s: got %q, want %q", req.URL, got, tc.want)
				}
				switch req.URL.Path {
				case "/start":
					return redirect("https://other.example.com:8443/next"), nil
				case "/next":
					return redirect("/end"), nil
				default:
					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}
			})
			client := httpclient.New(httpclient.WithTransport(rt), httpclient.WithHeaderName(header))
			ctx := requestctx.WithRequestID(t.Context(), "from-ctx")
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/start", nil)
			if tc.explicit != "" {
				req.Header.Set(header, tc.explicit)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if req.Header.Get(header) != tc.explicit {
				t.Fatal("redirect changed the original request header")
			}
		})
	}
}

func redirect(location string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusFound,
		Header:     http.Header{"Location": {location}},
		Body:       http.NoBody,
	}
}

func TestRedirectPreservesLiteralRequestID(t *testing.T) {
	// A header literal can use a different spelling than Header.Set.
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var ids []string
		for k, values := range req.Header {
			if strings.EqualFold(k, "X-Request-ID") {
				ids = append(ids, values...)
			}
		}
		if len(ids) != 1 || ids[0] != "chosen" {
			t.Errorf("expected only the explicit ID, got %v", ids)
		}
		if req.URL.Host == "first.example" {
			return redirect("https://second.example/"), nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	ctx := requestctx.WithRequestID(t.Context(), "from-ctx")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://first.example/", nil)
	req.Header = http.Header{"X-Request-ID": {"chosen"}}
	resp, err := httpclient.New(httpclient.WithTransport(rt)).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
}

func TestDoCheckedRedirectFailure(t *testing.T) {
	for _, tc := range []struct {
		name, service, wantService string
		cause                      error
	}{
		{"status", "", "other.example.com", nil},
		{"network", "billing", "billing", errors.New("offline")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/start" {
					return redirect("https://other.example.com/end?token=secret"), nil
				}
				if got := req.Header.Get("X-Request-ID"); got != "trace-id" {
					t.Errorf("redirect request ID = %q, want trace-id", got)
				}
				if tc.cause != nil {
					return nil, tc.cause
				}
				return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody}, nil
			})
			client := httpclient.New(httpclient.WithTransport(rt))
			ctx := requestctx.WithRequestID(t.Context(), "trace-id")
			ctx = requestctx.WithServiceName(ctx, "shop")
			ctx = requestctx.WithLogger(ctx, logger)
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com/start", nil)
			_, err := httpclient.DoChecked(client, req, tc.service)
			var ue *httpclient.Error
			if !errors.As(err, &ue) || ue.Method != http.MethodGet ||
				ue.URL != "https://other.example.com/end" || ue.Service != tc.wantService {
				t.Fatalf("unexpected redirect error: %v", err)
			}
			for _, field := range []string{"upstream=" + tc.wantService, "method=GET", "url=" + ue.URL, "request_id=trace-id", "service=shop"} {
				if strings.Count(logs.String(), field) != 1 {
					t.Errorf("expected %q once in %q", field, logs.String())
				}
			}
			if strings.Contains(logs.String(), "secret") {
				t.Error("logged redirect query")
			}
		})
	}
}

func TestDoCheckedRedirectPolicy(t *testing.T) {
	calls := 0
	rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return redirect("/loop"), nil
	})
	client := httpclient.New(httpclient.WithTransport(rt))
	run := func() error {
		calls = 0
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/start", nil)
		_, err := httpclient.DoChecked(client, req, "example")
		return err
	}
	if err := run(); !errors.Is(err, httpclient.ErrUpstreamService) || calls != 10 || client.CheckRedirect != nil {
		t.Fatalf("default redirect policy: %v after %d calls", err, calls)
	}
	denied := errors.New("redirect denied")
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return denied }
	if err := run(); !errors.Is(err, denied) || calls != 1 {
		t.Fatalf("custom redirect policy: %v after %d calls", err, calls)
	}
}

func TestDoCheckedStatusClassification(t *testing.T) {
	t.Run("2xx returns response with open body", func(t *testing.T) {
		body := &trackingBody{data: []byte(`{"ok":true}`)}
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusCreated, Body: body}, nil
		})))
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.github.com/repos", nil)
		resp, err := httpclient.DoChecked(client, req, "github")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if body.closed {
			t.Fatal("DoChecked closed body on 2xx response")
		}
		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || string(data) != `{"ok":true}` {
			t.Fatalf("body = %q, %v", data, err)
		}
	})

	cases := []struct {
		status int
		want   error
	}{
		{http.StatusBadRequest, httpclient.ErrUpstreamRequest},
		{http.StatusUnprocessableEntity, httpclient.ErrUpstreamRequest},
		{http.StatusUnauthorized, httpclient.ErrUpstreamService},
		{http.StatusForbidden, httpclient.ErrUpstreamService},
		{http.StatusNotFound, httpclient.ErrUpstreamService},
		{http.StatusTooManyRequests, httpclient.ErrUpstreamService},
		{http.StatusInternalServerError, httpclient.ErrUpstreamService},
		{http.StatusBadGateway, httpclient.ErrUpstreamService},
		{http.StatusServiceUnavailable, httpclient.ErrUpstreamService},
	}

	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			body := &trackingBody{data: []byte(`{"secret":"upstream internal body"}`)}
			client := httpclient.New(
				httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Body: body}, nil
				})),
			)
			ctx := requestctx.WithLogger(t.Context(), logger)
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos?token=secret123", nil)
			resp, err := httpclient.DoChecked(client, req, "github")
			if resp != nil {
				t.Fatal("expected nil response on error")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("status %d: got %v, want %v", tc.status, err, tc.want)
			}
			var ue *httpclient.Error
			if !errors.As(err, &ue) {
				t.Fatalf("expected *httpclient.Error, got %T", err)
			}
			if ue.StatusCode != tc.status || ue.Service != "github" || ue.Method != http.MethodGet {
				t.Fatalf("unexpected error fields: %+v", ue)
			}
			if !body.closed || body.readN != len(body.data) {
				t.Fatalf("body not drained and closed: readN=%d closed=%t", body.readN, body.closed)
			}
			if strings.Contains(err.Error(), "upstream internal body") || strings.Contains(err.Error(), "secret123") {
				t.Fatalf("error leaked body or query: %q", err.Error())
			}
			if strings.Contains(logs.String(), "upstream internal body") || strings.Contains(logs.String(), "secret123") {
				t.Fatalf("logs leaked body or query: %q", logs.String())
			}
			if !strings.Contains(logs.String(), "upstream=github") {
				t.Fatalf("expected structured upstream log, got %q", logs.String())
			}
		})
	}

	t.Run("nil error response body does not panic", func(t *testing.T) {
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusInternalServerError}, nil
		})))
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/nil-body", nil)
		_, err := httpclient.DoChecked(client, req, "example")
		if !errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatalf("got %v, want ErrUpstreamService", err)
		}
	})

	t.Run("close upgraded connection without reading", func(t *testing.T) {
		body := &trackingBody{data: []byte("upgraded stream")}
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusSwitchingProtocols, Body: body}, nil
		})))
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/upgrade", nil)
		_, err := httpclient.DoChecked(client, req, "upgrade")
		if !errors.Is(err, httpclient.ErrUpstreamService) || !body.closed || body.readN != 0 {
			t.Fatalf("err=%v closed=%t read=%d", err, body.closed, body.readN)
		}
	})

	t.Run("skip draining when connection will close or body exceeds limit", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			resp func(io.ReadCloser) *http.Response
		}{
			{
				name: "Connection close",
				resp: func(body io.ReadCloser) *http.Response {
					return &http.Response{StatusCode: http.StatusBadGateway, Close: true, Body: body}
				},
			},
			{
				name: "known large ContentLength",
				resp: func(body io.ReadCloser) *http.Response {
					return &http.Response{StatusCode: http.StatusBadGateway, ContentLength: 256 << 10, Body: body}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				body := &trackingBody{data: bytes.Repeat([]byte("a"), 256<<10)}
				client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
					return tc.resp(body), nil
				})))
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.com/skip", nil)
				_, err := httpclient.DoChecked(client, req, "example")
				if !errors.Is(err, httpclient.ErrUpstreamService) || !body.closed || body.readN != 0 {
					t.Fatalf("err=%v closed=%t read=%d", err, body.closed, body.readN)
				}
			})
		}
	})

	t.Run("large error body drain is bounded", func(t *testing.T) {
		body := &trackingBody{data: bytes.Repeat([]byte("a"), 256<<10)}
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: body}, nil
		})))
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.com/big", nil)
		_, err := httpclient.DoChecked(client, req, "example")
		if !errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatalf("got %v, want ErrUpstreamService", err)
		}
		if !body.closed {
			t.Fatal("expected body to be closed")
		}
		if body.readN != 64<<10 {
			t.Fatalf("drained %d bytes, want bounded 64 KiB", body.readN)
		}
	})
}

func TestDoCheckedTransportErrorsAndContext(t *testing.T) {
	t.Run("network error maps to ErrUpstreamService and preserves cause", func(t *testing.T) {
		var logs bytes.Buffer
		ctx := requestctx.WithRequestID(t.Context(), "req-net-1")
		ctx = requestctx.WithLogger(ctx, slog.New(slog.NewTextHandler(&logs, nil)))

		netErr := errors.New("connection refused")
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, netErr
		})))
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/v1?api_key=hidden", nil)
		_, err := httpclient.DoChecked(client, req, "")
		if !errors.Is(err, httpclient.ErrUpstreamService) || !errors.Is(err, netErr) {
			t.Fatalf("got %v, want ErrUpstreamService wrapping %v", err, netErr)
		}
		var ue *httpclient.Error
		if !errors.As(err, &ue) || ue.Service != "api.example.com" || ue.StatusCode != 0 {
			t.Fatalf("unexpected error: %+v", ue)
		}
		if strings.Contains(logs.String(), "hidden") || !strings.Contains(logs.String(), "request_id=req-net-1") {
			t.Fatalf("unexpected log output: %q", logs.String())
		}
	})

	t.Run("client timeout maps to ErrUpstreamService", func(t *testing.T) {
		client := httpclient.New(
			httpclient.WithTimeout(20*time.Millisecond),
			httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				<-req.Context().Done()
				return nil, req.Context().Err()
			})),
		)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://slow.example.com/data", nil)
		_, err := httpclient.DoChecked(client, req, "slow")
		if !errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatalf("got %v, want ErrUpstreamService", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected wrapped DeadlineExceeded, got %v", err)
		}
	})

	t.Run("caller cancellation returns original context.Canceled without upstream log", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(requestctx.WithLogger(t.Context(), logger))
		client := httpclient.New(
			httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				cancel()
				return nil, req.Context().Err()
			})),
		)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/cancel", nil)
		_, err := httpclient.DoChecked(client, req, "example")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		if errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatalf("caller cancel must not be classified as ErrUpstreamService: %v", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("expected no upstream error log on cancel, got %q", logs.String())
		}
	})

	t.Run("caller cancellation with custom cause returns context.Canceled without upstream log", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancelCause(requestctx.WithLogger(t.Context(), logger))
		shutdown := errors.New("shutting down")
		client := httpclient.New(
			httpclient.WithTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				cancel(shutdown)
				return nil, context.Cause(req.Context())
			})),
		)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/cancel-cause", nil)
		_, err := httpclient.DoChecked(client, req, "example")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		if errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatalf("caller cancel cause must not be classified as ErrUpstreamService: %v", err)
		}
		if logs.Len() != 0 {
			t.Fatalf("expected no upstream error log on cancel cause, got %q", logs.String())
		}
	})

	t.Run("non-cancel transport error is preserved even if context cancels afterward", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(requestctx.WithLogger(t.Context(), logger))
		netErr := errors.New("connection refused")
		client := httpclient.New(
			httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
				cancel()
				return nil, netErr
			})),
		)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/race", nil)
		_, err := httpclient.DoChecked(client, req, "example")
		if !errors.Is(err, httpclient.ErrUpstreamService) || !errors.Is(err, netErr) {
			t.Fatalf("got %v, want ErrUpstreamService wrapping %v", err, netErr)
		}
	})

	t.Run("pre-expired context skips upstream call", func(t *testing.T) {
		var called atomic.Bool
		client := httpclient.New(httpclient.WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			called.Store(true)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})))
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		body := &trackingBody{data: []byte("upload")}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.example.com/expired", body)
		_, err := httpclient.DoChecked(client, req, "example")
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatalf("got %v, want raw context.DeadlineExceeded", err)
		}
		if called.Load() {
			t.Fatal("upstream should not be called when context is already expired")
		}
		if !body.closed || body.readN != 0 {
			t.Fatal("request body should be closed without reading")
		}
	})

	t.Run("nil client or request returns error", func(t *testing.T) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://api.example.com", nil)
		if _, err := httpclient.DoChecked(nil, req, "example"); err == nil {
			t.Fatal("expected error for nil client")
		}
		if _, err := httpclient.DoChecked(httpclient.New(), nil, "example"); err == nil {
			t.Fatal("expected error for nil request")
		}
	})
}
