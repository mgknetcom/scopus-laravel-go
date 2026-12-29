package scopus

import (
	"errors"
	"fmt"
	"time"
)

// ErrConfiguration is the base of all configuration errors. A configuration
// error is returned before any HTTP request is made.
var ErrConfiguration = errors.New("scopus: configuration error")

// Configuration errors. Each one matches ErrConfiguration with errors.Is.
var (
	ErrMissingAPIKey   = fmt.Errorf("%w: API key is not configured", ErrConfiguration)
	ErrInvalidAuthorID = fmt.Errorf("%w: author ID must contain 10 to 20 digits", ErrConfiguration)
	ErrInvalidEID      = fmt.Errorf("%w: EID must not be empty", ErrConfiguration)
	ErrInvalidEndpoint = fmt.Errorf("%w: endpoint must be an absolute http or https URL", ErrConfiguration)
)

// Sentinel errors matched by *APIError with errors.Is.
var (
	// ErrUnauthorized: Scopus rejected the API key, the institution token or
	// the entitlement (HTTP 401 or 403).
	ErrUnauthorized = errors.New("scopus: credentials or entitlement rejected")
	// ErrNotFound: the requested record does not exist (HTTP 404).
	ErrNotFound = errors.New("scopus: record not found")
	// ErrRateLimited: the request quota or the rate limit was reached
	// (HTTP 429). See APIError.RetryAfter.
	ErrRateLimited = errors.New("scopus: quota or rate limit reached")
	// ErrQuotaExceeded: the weekly quota of the API key is used up. Every
	// ErrQuotaExceeded error is also an ErrRateLimited error.
	ErrQuotaExceeded = errors.New("scopus: quota exceeded")
	// ErrServer: Scopus answered with HTTP 5xx.
	ErrServer = errors.New("scopus: server error")
	// ErrInvalidResponse: a successful response did not contain the
	// expected JSON.
	ErrInvalidResponse = errors.New("scopus: invalid response")
	// ErrConnection: the request did not reach Scopus or no response came
	// back (DNS, TCP, TLS, timeout).
	ErrConnection = errors.New("scopus: connection failed")
)

// Quota is the request quota Scopus reports in the X-RateLimit-* headers.
// A zero value means the headers were absent.
type Quota struct {
	// Limit is the weekly quota of the API key (X-RateLimit-Limit).
	Limit int
	// Remaining is what is left of it (X-RateLimit-Remaining).
	Remaining int
	// Reset is when the quota is renewed (X-RateLimit-Reset).
	Reset time.Time
}

// APIError is returned when a request reached Scopus (or tried to) and did
// not produce a usable result. Its message never contains the API key, the
// institution token or the low-level network details.
type APIError struct {
	// StatusCode is the HTTP status, or 0 when no response was received.
	StatusCode int
	// Retryable reports whether the same request may succeed later
	// (timeouts, 408, 429, 5xx, connection errors).
	Retryable bool
	// RetryAfter is the delay before retrying a 429 response, taken from
	// Retry-After or, when it is absent, from X-RateLimit-Reset, capped by
	// Config.MaxRetryAfter. It is meaningful only when HasRetryAfter is true.
	RetryAfter    time.Duration
	HasRetryAfter bool
	// Quota is the quota reported with the response, if any.
	Quota Quota

	message string
	kind    error
	err     error
}

// Error implements error.
func (e *APIError) Error() string { return e.message }

// Unwrap returns the underlying cause (for example a context error) so that
// errors.Is(err, context.DeadlineExceeded) works.
func (e *APIError) Unwrap() error { return e.err }

// Is matches the sentinel errors of this package.
func (e *APIError) Is(target error) bool {
	if e.kind == nil {
		return false
	}
	if target == e.kind {
		return true
	}
	return e.kind == ErrQuotaExceeded && target == ErrRateLimited
}

// IsRetryable reports whether err is an *APIError that may succeed on a later
// attempt.
func IsRetryable(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Retryable
}

// RetryAfter returns the delay suggested by Scopus for err, if any.
func RetryAfter(err error) (time.Duration, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.HasRetryAfter {
		return apiErr.RetryAfter, true
	}
	return 0, false
}

func invalidResponse(message string, status int) *APIError {
	return &APIError{StatusCode: status, message: "scopus: " + message, kind: ErrInvalidResponse}
}
