package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// testNow is the fixed "current time" used by tests.
var testNow = time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

// newTestClient returns a Client that talks to a local test server running
// handler instead of Microsoft, and whose clock is frozen at testNow.
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &Client{
		ClientID:   "test-client-id",
		Authority:  srv.URL,
		HTTPClient: srv.Client(),
		now:        func() time.Time { return testNow },
	}
}

// writeJSON writes v as a JSON response with the given status code.
func writeJSON(t *testing.T, w http.ResponseWriter, status int, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encoding response: %v", err)
	}
}
