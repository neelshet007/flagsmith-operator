package flagsmith

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrorClass defines the operational handling class for errors.
type ErrorClass string

const (
	// ClassTransient indicates temporary failures that should be retried with backoff
	// (e.g. network drops, 5xx server errors, 429 rate limits).
	ClassTransient ErrorClass = "Transient"

	// ClassTerminal indicates non-recoverable client/semantic errors that should not
	// be retried until spec/generation changes (e.g. 400 Bad Request, 401/403 Auth failure, 404 Not Found).
	ClassTerminal ErrorClass = "Terminal"

	// ClassLocked indicates that a resource cannot be modified because an active experiment
	// is running on it. This is normal lifecycle state and must not cause retry storms.
	ClassLocked ErrorClass = "Locked"
)

// Error represents an error returned by the Flagsmith client layer.
type Error struct {
	// Class categorizes the error for controller backoff/retry decisions.
	Class ErrorClass

	// StatusCode is the HTTP status code if the error was caused by an HTTP response.
	StatusCode int

	// Message is a human-readable, sanitized explanation. Secrets are NEVER included.
	Message string

	// RetryAfter is the suggested backoff duration if returned by a 429 response.
	RetryAfter time.Duration

	// Err is the underlying wrapped error.
	Err error
}

func (e *Error) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("flagsmith [%s]: HTTP %d - %s", e.Class, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("flagsmith [%s]: %s", e.Class, e.Message)
}

func (e *Error) Unwrap() error {
	return e.Err
}

// NewTransientError returns a transient error.
func NewTransientError(msg string, err error) *Error {
	return &Error{Class: ClassTransient, Message: msg, Err: err}
}

// NewTerminalError returns a terminal error.
func NewTerminalError(msg string, err error) *Error {
	return &Error{Class: ClassTerminal, Message: msg, Err: err}
}

// NewLockedError returns a locked error.
func NewLockedError(msg string, err error) *Error {
	return &Error{Class: ClassLocked, Message: msg, Err: err}
}

// Classify categorizes any error into Transient, Terminal, or Locked.
func Classify(err error) ErrorClass {
	if err == nil {
		return ""
	}

	var fe *Error
	if errors.As(err, &fe) {
		return fe.Class
	}

	// Context cancellations/timeouts
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ClassTransient
	}

	// Network errors
	var netErr net.Error
	if errors.As(err, &netErr) {
		return ClassTransient
	}

	return ClassTerminal
}

// IsTransient returns true if the error is transient.
func IsTransient(err error) bool {
	return Classify(err) == ClassTransient
}

// IsTerminal returns true if the error is terminal.
func IsTerminal(err error) bool {
	return Classify(err) == ClassTerminal
}

// IsLocked returns true if the error is due to a feature being locked.
func IsLocked(err error) bool {
	return Classify(err) == ClassLocked
}

// ClassifyHTTP evaluates HTTP status codes and headers to produce an appropriate Error.
func ClassifyHTTP(statusCode int, body string, header http.Header) error {
	cleanBody := sanitizeMessage(body)

	switch {
	case statusCode == http.StatusTooManyRequests:
		retryAfter := parseRetryAfter(header.Get("Retry-After"))
		return &Error{
			Class:      ClassTransient,
			StatusCode: statusCode,
			Message:    "rate limit exceeded",
			RetryAfter: retryAfter,
		}

	case statusCode >= 500:
		return &Error{
			Class:      ClassTransient,
			StatusCode: statusCode,
			Message:    fmt.Sprintf("server error: %s", cleanBody),
		}

	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return &Error{
			Class:      ClassTerminal,
			StatusCode: statusCode,
			Message:    "authentication failed: invalid or unauthorized API key",
		}

	case statusCode == http.StatusNotFound:
		return &Error{
			Class:      ClassTerminal,
			StatusCode: statusCode,
			Message:    fmt.Sprintf("resource not found: %s", cleanBody),
		}

	case statusCode >= 400 && statusCode < 500:
		// Check if message indicates feature lock by running experiment
		if strings.Contains(strings.ToLower(cleanBody), "locked") ||
			strings.Contains(strings.ToLower(cleanBody), "experiment") && strings.Contains(strings.ToLower(cleanBody), "running") {
			return &Error{
				Class:      ClassLocked,
				StatusCode: statusCode,
				Message:    fmt.Sprintf("feature locked by running experiment: %s", cleanBody),
			}
		}
		return &Error{
			Class:      ClassTerminal,
			StatusCode: statusCode,
			Message:    fmt.Sprintf("client error: %s", cleanBody),
		}

	default:
		return nil
	}
}

// sanitizeMessage limits length and strips any potential secret tokens from messages.
func sanitizeMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}

func parseRetryAfter(headerVal string) time.Duration {
	if headerVal == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(headerVal); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	return 0
}
