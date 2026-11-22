package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCheckerStatuses(t *testing.T) {
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		wantStatus Status
		wantHTTP   int
	}{
		{
			name: "healthy",
			handler: func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(http.StatusNoContent)
			},
			wantStatus: StatusHealthy,
			wantHTTP:   http.StatusNoContent,
		},
		{
			name: "server error",
			handler: func(writer http.ResponseWriter, _ *http.Request) {
				http.Error(writer, "failed", http.StatusInternalServerError)
			},
			wantStatus: StatusUnhealthy,
			wantHTTP:   http.StatusInternalServerError,
		},
		{
			name: "redirect is not accepted",
			handler: func(writer http.ResponseWriter, request *http.Request) {
				http.Redirect(writer, request, "/elsewhere", http.StatusFound)
			},
			wantStatus: StatusUnhealthy,
			wantHTTP:   http.StatusFound,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(test.handler)
			t.Cleanup(server.Close)

			checker := New(time.Second, false)
			result := checker.Check(context.Background(), server.URL)
			if result.Status != test.wantStatus {
				t.Fatalf("Status = %q, want %q (error: %s)", result.Status, test.wantStatus, result.Error)
			}
			if result.HTTPStatus != test.wantHTTP {
				t.Fatalf("HTTPStatus = %d, want %d", result.HTTPStatus, test.wantHTTP)
			}
		})
	}
}

func TestCheckerRejectsUnsafeTargets(t *testing.T) {
	checker := New(time.Second, false)
	tests := []string{
		"",
		"file:///etc/passwd",
		"http://user" + ":pass" + "@127.0.0.1/health",
		"http://192.0.2.10/health",
		"http://[::1",
	}
	for _, target := range tests {
		t.Run(target, func(t *testing.T) {
			result := checker.Check(context.Background(), target)
			if target == "" {
				if result.Status != StatusUnknown {
					t.Fatalf("Status = %q, want unknown", result.Status)
				}
				return
			}
			if result.Status != StatusUnhealthy {
				t.Fatalf("Status = %q, want unhealthy", result.Status)
			}
		})
	}
}

func TestCheckAll(t *testing.T) {
	healthy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(healthy.Close)
	unhealthy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unhealthy.Close)

	checker := New(time.Second, false)
	results := checker.CheckAll(context.Background(), []Target{
		{ID: "healthy", URL: healthy.URL},
		{ID: "unhealthy", URL: unhealthy.URL},
		{ID: "skipped"},
	})
	if len(results) != 3 {
		t.Fatalf("len(results) = %d", len(results))
	}
	if results["healthy"].Status != StatusHealthy {
		t.Fatalf("healthy = %#v", results["healthy"])
	}
	if results["unhealthy"].Status != StatusUnhealthy {
		t.Fatalf("unhealthy = %#v", results["unhealthy"])
	}
	if results["skipped"].Status != StatusUnknown {
		t.Fatalf("skipped = %#v", results["skipped"])
	}
}
