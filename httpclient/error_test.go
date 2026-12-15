package httpclient_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/TTWShell/zodiac-core/httpclient"
	"github.com/TTWShell/zodiac-core/requestctx"
)

func TestDoCheckedRedactsTransportErrors(t *testing.T) {
	const target = "https://user:private-password@example.com/path?token=private-token"
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"invalid redirect", nil},
		{"custom transport", errors.New("failed to send to " + target)},
		{"nested URL error", &url.Error{Op: "Get", URL: target, Err: context.DeadlineExceeded}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs strings.Builder
			rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
				if tc.cause != nil {
					return nil, tc.cause
				}
				// net/http includes the entire invalid Location in its parse error.
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": {target + "#%zz"}},
					Body:       http.NoBody,
				}, nil
			})
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			client := httpclient.New(httpclient.WithTransport(rt))
			ctx := requestctx.WithLogger(t.Context(), logger)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = httpclient.DoChecked(client, req, "example")
			var urlErr *url.Error
			if !errors.Is(err, httpclient.ErrUpstreamService) || !errors.As(err, &urlErr) {
				t.Fatalf("expected upstream service error wrapping *url.Error, got %v", err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatal("original transport error missing from chain")
			}
			if logs.Len() == 0 {
				t.Fatal("missing upstream warning")
			}
			for _, secret := range []string{"private-password", "private-token"} {
				if strings.Contains(err.Error(), secret) || strings.Contains(logs.String(), secret) {
					t.Fatalf("error or log contains %q", secret)
				}
			}
		})
	}
}

func TestErrorFormattingAndUnwrap(t *testing.T) {
	t.Run("status error matches sentinel and formats cleanly", func(t *testing.T) {
		err := &httpclient.Error{
			Kind:       httpclient.ErrUpstreamRequest,
			Service:    "github",
			Method:     http.MethodPost,
			URL:        "https://api.github.com/repos",
			StatusCode: http.StatusUnprocessableEntity,
		}
		if !errors.Is(err, httpclient.ErrUpstreamRequest) {
			t.Fatal("expected errors.Is(ErrUpstreamRequest)")
		}
		if errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatal("did not expect errors.Is(ErrUpstreamService)")
		}
		var target *httpclient.Error
		if !errors.As(err, &target) || target.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("errors.As failed: %+v", target)
		}
		want := "UPSTREAM_REQUEST_ERROR: github POST https://api.github.com/repos returned HTTP 422"
		if err.Error() != want {
			t.Fatalf("Error() = %q, want %q", err.Error(), want)
		}
	})

	t.Run("transport error unwraps cause without leaking URL query", func(t *testing.T) {
		rawErr := &url.Error{
			Op:  "Get",
			URL: "https://user:secret@api.example.com/v1/items?api_key=supersecret",
			Err: context.DeadlineExceeded,
		}
		err := &httpclient.Error{
			Kind:    httpclient.ErrUpstreamService,
			Service: "billing",
			Method:  http.MethodGet,
			URL:     "https://api.example.com/v1/items",
			Cause:   rawErr,
		}
		if !errors.Is(err, httpclient.ErrUpstreamService) {
			t.Fatal("expected errors.Is(ErrUpstreamService)")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("expected errors.Is(context.DeadlineExceeded)")
		}
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatal("expected errors.As(net.Error) with Timeout()")
		}
		msg := err.Error()
		if strings.Contains(msg, "supersecret") || strings.Contains(msg, "user:secret") {
			t.Fatalf("error message leaked sensitive URL data: %q", msg)
		}
		if !strings.Contains(msg, "context deadline exceeded") {
			t.Fatalf("error message missing underlying cause: %q", msg)
		}
		data, jerr := json.Marshal(err)
		if jerr != nil {
			t.Fatalf("json.Marshal failed: %v", jerr)
		}
		if strings.Contains(string(data), "supersecret") || strings.Contains(string(data), "user:secret") {
			t.Fatalf("JSON leaked sensitive Cause data: %s", data)
		}
	})

	t.Run("zero-value Error formats safely", func(t *testing.T) {
		err := &httpclient.Error{}
		if got := err.Error(); got != "UPSTREAM_ERROR" {
			t.Fatalf("Error() = %q, want %q", got, "UPSTREAM_ERROR")
		}
		if err.Unwrap() != nil {
			t.Fatalf("Unwrap() = %v, want nil", err.Unwrap())
		}
	})

	t.Run("transport cause buckets stay fixed and diagnostic", func(t *testing.T) {
		cases := []struct {
			name  string
			cause error
			want  string
		}{
			{"dns", &net.DNSError{Name: "secret.internal", Err: "no such host"}, "DNS lookup failed"},
			{"tls", x509.UnknownAuthorityError{}, "TLS handshake failed"},
			{"refused", syscall.ECONNREFUSED, "connection refused"},
			{"eof", io.ErrUnexpectedEOF, "unexpected EOF"},
			{"fallback", errors.New("raw error with secret"), "HTTP request failed"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := &httpclient.Error{
					Kind:    httpclient.ErrUpstreamService,
					Service: "svc",
					Method:  http.MethodGet,
					URL:     "https://api.example.com/v1",
					Cause:   tc.cause,
				}
				if !strings.HasSuffix(err.Error(), ": "+tc.want) {
					t.Fatalf("Error() = %q, want suffix %q", err.Error(), ": "+tc.want)
				}
				if strings.Contains(err.Error(), "secret") {
					t.Fatalf("Error() leaked secret: %q", err.Error())
				}
			})
		}
	})
}
