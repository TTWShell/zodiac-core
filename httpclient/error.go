package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
)

var (
	// ErrUpstreamRequest indicates the upstream rejected the request (HTTP 400 or 422).
	ErrUpstreamRequest = errors.New("UPSTREAM_REQUEST_ERROR")

	// ErrUpstreamService indicates an upstream failure, including non-2xx statuses
	// other than 400/422, network errors, and timeouts.
	ErrUpstreamService = errors.New("UPSTREAM_SERVICE_ERROR")
)

// Error describes a classified upstream HTTP failure.
//
// Use [errors.Is] with [ErrUpstreamRequest] or [ErrUpstreamService] for coarse
// classification, or [errors.As] to inspect StatusCode, Service, Method, URL,
// and Cause. Cause retains the original error and may contain sensitive data.
// Log the Error itself instead of its Cause.
type Error struct {
	Kind       error  `json:"-"`
	Service    string `json:"service,omitempty"`
	Method     string `json:"method,omitempty"`
	URL        string `json:"url,omitempty"`
	StatusCode int    `json:"status_code,omitempty"`
	Cause      error  `json:"-"`
}

// Error returns a sanitized error message without URL query parameters or userinfo.
func (e *Error) Error() string {
	var b strings.Builder
	if e.Kind != nil {
		b.WriteString(e.Kind.Error())
	} else {
		b.WriteString("UPSTREAM_ERROR")
	}

	target := strings.TrimSpace(strings.Join(nonEmpty(e.Service, e.Method, e.URL), " "))
	if target != "" {
		b.WriteString(": ")
		b.WriteString(target)
	}
	if e.StatusCode > 0 {
		fmt.Fprintf(&b, " returned HTTP %d", e.StatusCode)
	} else if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(sanitizeCause(e.Cause))
	}
	return b.String()
}

// Unwrap exposes both the classification sentinel and the underlying cause
// to [errors.Is] and [errors.As].
func (e *Error) Unwrap() []error {
	var errs []error
	if e.Kind != nil {
		errs = append(errs, e.Kind)
	}
	if e.Cause != nil {
		errs = append(errs, e.Cause)
	}
	return errs
}

func classifyStatus(statusCode int) error {
	switch statusCode {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return ErrUpstreamRequest
	default:
		return ErrUpstreamService
	}
}

func sanitizeURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	clean := url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   u.Path,
	}
	return clean.String()
}

// Even the inner error of a url.Error can quote an entire redirect URL.
// Use fixed descriptions and leave the original error available via Unwrap.
func sanitizeCause(err error) string {
	var dnsErr *net.DNSError
	var netErr net.Error
	var tlsCertErr *tls.CertificateVerificationError
	var tlsRecordErr tls.RecordHeaderError
	var x509Unknown x509.UnknownAuthorityError
	var x509Invalid x509.CertificateInvalidError
	var x509Host x509.HostnameError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded.Error()
	case errors.Is(err, context.Canceled):
		return context.Canceled.Error()
	case errors.As(err, &dnsErr):
		return "DNS lookup failed"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "network timeout"
	case errors.As(err, &tlsCertErr) || errors.As(err, &tlsRecordErr) ||
		errors.As(err, &x509Unknown) || errors.As(err, &x509Invalid) || errors.As(err, &x509Host):
		return "TLS handshake failed"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	default:
		return "HTTP request failed"
	}
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
