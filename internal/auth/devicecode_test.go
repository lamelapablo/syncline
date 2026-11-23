package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRequestDeviceCode(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/devicecode" {
			t.Errorf("path = %s, want /devicecode", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parsing form: %v", err)
		}
		if got := r.PostForm.Get("client_id"); got != "test-client-id" {
			t.Errorf("client_id = %q, want %q", got, "test-client-id")
		}
		if got := r.PostForm.Get("scope"); got != Scope {
			t.Errorf("scope = %q, want %q", got, Scope)
		}

		writeJSON(t, w, http.StatusOK, map[string]any{
			"device_code":      "the-device-code",
			"user_code":        "ABCD-1234",
			"verification_uri": "https://microsoft.com/devicelogin",
			"expires_in":       900,
			"interval":         5,
			"message":          "To sign in, use a web browser...",
		})
	})

	got, err := c.RequestDeviceCode(context.Background())
	if err != nil {
		t.Fatalf("RequestDeviceCode() error = %v", err)
	}

	want := DeviceCode{
		DeviceCode:      "the-device-code",
		UserCode:        "ABCD-1234",
		VerificationURI: "https://microsoft.com/devicelogin",
		Interval:        5 * time.Second,
		ExpiresAt:       testNow.Add(900 * time.Second),
	}
	if got != want {
		t.Errorf("RequestDeviceCode() = %+v\nwant %+v", got, want)
	}
}

func TestRequestDeviceCodeOAuthError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusBadRequest, map[string]any{
			"error":             "invalid_client",
			"error_description": "AADSTS700016: Application not found.",
		})
	})

	_, err := c.RequestDeviceCode(context.Background())

	var oauthErr *OAuthError
	if !errors.As(err, &oauthErr) {
		t.Fatalf("error = %v, want an *OAuthError", err)
	}
	if oauthErr.Code != "invalid_client" {
		t.Errorf("Code = %q, want %q", oauthErr.Code, "invalid_client")
	}
	if !strings.Contains(err.Error(), "Application not found") {
		t.Errorf("error = %q, want it to include the description", err)
	}
}

func TestRequestDeviceCodeUnexpectedResponse(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	})

	_, err := c.RequestDeviceCode(context.Background())
	if err == nil {
		t.Fatal("RequestDeviceCode() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("error = %q, want it to mention the status code", err)
	}
}
