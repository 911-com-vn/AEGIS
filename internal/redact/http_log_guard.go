package redact

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
)

// SafeHTTPLogMessage is emitted instead of dynamic transport errors inside a
// sensitive HTTP call scope (DF-17 / R38, inspired by Dify request_log_protection).
const SafeHTTPLogMessage = "sensitive HTTP request failed; dynamic transport details redacted"

type sensitiveLogCtxKey struct{}

// WithSensitiveHTTPLog marks ctx so wrapped HTTP transports redact URLs,
// paths, query parameters, and underlying error strings from returned errors.
func WithSensitiveHTTPLog(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sensitiveLogCtxKey{}, true)
}

// IsSensitiveHTTPLog reports whether ctx is marked sensitive.
func IsSensitiveHTTPLog(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(sensitiveLogCtxKey{}).(bool)
	return ok && v
}

// SensitiveTransportError carries only a static category and never quotes the
// raw URL, path, headers, or wrapped error message.
type SensitiveTransportError struct {
	Category string // timeout | tls_error | network_error
	timedOut bool
}

func (e *SensitiveTransportError) Error() string {
	return SafeHTTPLogMessage + " (" + e.Category + ")"
}

func (e *SensitiveTransportError) Timeout() bool   { return e.timedOut }
func (e *SensitiveTransportError) Temporary() bool { return e.timedOut }

// SanitizeHTTPError strips *url.Error wrappers produced by net/http.(*Client).Do
// so raw URLs and query parameters can NEVER leak into logs or returned errors
// when IsSensitiveHTTPLog(ctx) is true (fixes DF-17 / R38).
func SanitizeHTTPError(ctx context.Context, err error) error {
	if err == nil || !IsSensitiveHTTPLog(ctx) {
		return err
	}
	var stErr *SensitiveTransportError
	if errors.As(err, &stErr) {
		return stErr
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return classifySensitiveTransportErr(urlErr.Err)
	}
	return classifySensitiveTransportErr(err)
}

// DoSensitiveHTTP marks req's context as sensitive, executes client.Do(req),
// and strips any *url.Error wrapper before returning the error.
func DoSensitiveHTTP(client *http.Client, req *http.Request) (*http.Response, error) {
	if client == nil {
		client = &http.Client{Transport: SafeTransport(nil)}
	}
	sCtx := WithSensitiveHTTPLog(req.Context())
	resp, err := client.Do(req.WithContext(sCtx))
	if err != nil {
		return nil, SanitizeHTTPError(sCtx, err)
	}
	return resp, nil
}

type safeRoundTripper struct {
	base http.RoundTripper
}

// SafeTransport wraps base so transport errors produced while
// IsSensitiveHTTPLog(req.Context()) is true never leak URL credentials, paths,
// or dynamic diagnostics into logs or upstream error chains.
func SafeTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &safeRoundTripper{base: base}
}

func (t *safeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil && IsSensitiveHTTPLog(req.Context()) {
		return nil, classifySensitiveTransportErr(err)
	}
	return resp, err
}

func classifySensitiveTransportErr(err error) *SensitiveTransportError {
	if errors.Is(err, context.DeadlineExceeded) {
		return &SensitiveTransportError{Category: "timeout", timedOut: true}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return &SensitiveTransportError{Category: "timeout", timedOut: true}
	}
	var certErr x509.CertificateInvalidError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	if errors.As(err, &certErr) || errors.As(err, &unknownAuth) || errors.As(err, &hostErr) {
		return &SensitiveTransportError{Category: "tls_error"}
	}
	return &SensitiveTransportError{Category: "network_error"}
}
