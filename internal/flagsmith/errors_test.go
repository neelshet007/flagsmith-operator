package flagsmith_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

func TestErrorClassification(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		header     http.Header
		wantClass  flagsmith.ErrorClass
		wantRetry  time.Duration
	}{
		{
			name:       "Rate limit 429 with Retry-After header",
			statusCode: http.StatusTooManyRequests,
			body:       `{"detail": "Request was throttled."}`,
			header:     http.Header{"Retry-After": []string{"30"}},
			wantClass:  flagsmith.ClassTransient,
			wantRetry:  30 * time.Second,
		},
		{
			name:       "Server error 500",
			statusCode: http.StatusInternalServerError,
			body:       "Internal Server Error",
			header:     http.Header{},
			wantClass:  flagsmith.ClassTransient,
		},
		{
			name:       "Bad Gateway 502",
			statusCode: http.StatusBadGateway,
			body:       "Bad Gateway",
			header:     http.Header{},
			wantClass:  flagsmith.ClassTransient,
		},
		{
			name:       "Service Unavailable 503",
			statusCode: http.StatusServiceUnavailable,
			body:       "Service Unavailable",
			header:     http.Header{},
			wantClass:  flagsmith.ClassTransient,
		},
		{
			name:       "Unauthorized 401",
			statusCode: http.StatusUnauthorized,
			body:       `{"detail": "Invalid API Key"}`,
			header:     http.Header{},
			wantClass:  flagsmith.ClassTerminal,
		},
		{
			name:       "Forbidden 403",
			statusCode: http.StatusForbidden,
			body:       `{"detail": "Permission denied"}`,
			header:     http.Header{},
			wantClass:  flagsmith.ClassTerminal,
		},
		{
			name:       "Not Found 404",
			statusCode: http.StatusNotFound,
			body:       `{"detail": "Not found"}`,
			header:     http.Header{},
			wantClass:  flagsmith.ClassTerminal,
		},
		{
			name:       "Feature locked error 400",
			statusCode: http.StatusBadRequest,
			body:       `{"detail": "Cannot modify variations: feature is locked by a running experiment"}`,
			header:     http.Header{},
			wantClass:  flagsmith.ClassLocked,
		},
		{
			name:       "Generic client validation error 400",
			statusCode: http.StatusBadRequest,
			body:       `{"name": ["This field is required."]}`,
			header:     http.Header{},
			wantClass:  flagsmith.ClassTerminal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := flagsmith.ClassifyHTTP(tt.statusCode, tt.body, tt.header)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}

			class := flagsmith.Classify(err)
			if class != tt.wantClass {
				t.Errorf("got class %v, want %v", class, tt.wantClass)
			}

			var fe *flagsmith.Error
			if errors.As(err, &fe) {
				if tt.wantRetry > 0 && fe.RetryAfter != tt.wantRetry {
					t.Errorf("got retryAfter %v, want %v", fe.RetryAfter, tt.wantRetry)
				}
			}
		})
	}
}

func TestStandardErrorClassification(t *testing.T) {
	// Context Deadline
	if class := flagsmith.Classify(context.DeadlineExceeded); class != flagsmith.ClassTransient {
		t.Errorf("DeadlineExceeded classified as %v, want Transient", class)
	}

	// Context Canceled
	if class := flagsmith.Classify(context.Canceled); class != flagsmith.ClassTransient {
		t.Errorf("Canceled classified as %v, want Transient", class)
	}

	// Net error
	netErr := &net.DNSError{IsTimeout: true}
	if class := flagsmith.Classify(netErr); class != flagsmith.ClassTransient {
		t.Errorf("netErr classified as %v, want Transient", class)
	}

	// Helpers
	transient := flagsmith.NewTransientError("network drop", nil)
	if !flagsmith.IsTransient(transient) {
		t.Errorf("IsTransient returned false for transient error")
	}

	terminal := flagsmith.NewTerminalError("invalid spec", nil)
	if !flagsmith.IsTerminal(terminal) {
		t.Errorf("IsTerminal returned false for terminal error")
	}

	locked := flagsmith.NewLockedError("locked by experiment", nil)
	if !flagsmith.IsLocked(locked) {
		t.Errorf("IsLocked returned false for locked error")
	}
}

func TestSecretNeverLeakedInErrors(t *testing.T) {
	superSecretKey := "ser.supersecretapikey123456789"
	err := flagsmith.ClassifyHTTP(http.StatusUnauthorized, "Forbidden for key "+superSecretKey, http.Header{})

	errStr := err.Error()
	if strings.Contains(errStr, superSecretKey) {
		t.Fatalf("CRITICAL: Secret API key leaked in error string: %s", errStr)
	}
}
