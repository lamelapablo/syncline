package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
)

// recordSleeps replaces c's sleep function with one that returns at once
// and records every duration it was asked to wait.
func recordSleeps(c *Client) *[]time.Duration {
	var slept []time.Duration
	c.sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		return ctx.Err()
	}
	return &slept
}

// tokenServer answers the token endpoint with the given OAuth error codes, in
// order, and then with a successful token response.
func tokenServer(t *testing.T, errorCodes ...string) http.HandlerFunc {
	calls := 0
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			t.Errorf("path = %s, want /token", r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parsing form: %v", err)
		}
		wantForm := map[string]string{
			"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
			"client_id":   "test-client-id",
			"device_code": "the-device-code",
		}
		for key, want := range wantForm {
			if got := r.PostForm.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}

		defer func() { calls++ }()
		if calls < len(errorCodes) {
			writeJSON(t, w, http.StatusBadRequest, map[string]string{"error": errorCodes[calls]})
			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"token_type":    "Bearer",
			"access_token":  "the-access-token",
			"refresh_token": "the-refresh-token",
			"expires_in":    3600,
			"scope":         "Files.ReadWrite User.Read",
		})
	}
}

func testDeviceCode() DeviceCode {
	return DeviceCode{
		DeviceCode: "the-device-code",
		Interval:   5 * time.Second,
		ExpiresAt:  testNow.Add(15 * time.Minute),
	}
}

func TestPollTokenWaitsUntilAuthorized(t *testing.T) {
	c := newTestClient(t, tokenServer(t, "authorization_pending", "authorization_pending"))
	slept := recordSleeps(c)

	got, err := c.PollToken(context.Background(), testDeviceCode())
	if err != nil {
		t.Fatalf("PollToken() error = %v", err)
	}

	want := Token{
		AccessToken:  "the-access-token",
		RefreshToken: "the-refresh-token",
		ExpiresAt:    testNow.Add(time.Hour),
	}
	if got != want {
		t.Errorf("PollToken() = %+v\nwant %+v", got, want)
	}

	wantSleeps := []time.Duration{5 * time.Second, 5 * time.Second, 5 * time.Second}
	if !slices.Equal(*slept, wantSleeps) {
		t.Errorf("waited %v, want %v", *slept, wantSleeps)
	}
}

func TestPollTokenSlowsDownWhenAsked(t *testing.T) {
	c := newTestClient(t, tokenServer(t, "slow_down", "authorization_pending"))
	slept := recordSleeps(c)

	if _, err := c.PollToken(context.Background(), testDeviceCode()); err != nil {
		t.Fatalf("PollToken() error = %v", err)
	}

	// RFC 8628: after slow_down, the interval grows by 5 seconds for good.
	wantSleeps := []time.Duration{5 * time.Second, 10 * time.Second, 10 * time.Second}
	if !slices.Equal(*slept, wantSleeps) {
		t.Errorf("waited %v, want %v", *slept, wantSleeps)
	}
}

func TestPollTokenErrors(t *testing.T) {
	tests := []struct {
		name      string
		errorCode string
		wantErr   error
	}{
		{"user declined", "authorization_declined", ErrAuthorizationDeclined},
		{"code expired", "expired_token", ErrDeviceCodeExpired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, tokenServer(t, tt.errorCode))
			recordSleeps(c)

			_, err := c.PollToken(context.Background(), testDeviceCode())
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("PollToken() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestPollTokenUnknownOAuthError(t *testing.T) {
	c := newTestClient(t, tokenServer(t, "bad_verification_code"))
	recordSleeps(c)

	_, err := c.PollToken(context.Background(), testDeviceCode())

	var oauthErr *OAuthError
	if !errors.As(err, &oauthErr) || oauthErr.Code != "bad_verification_code" {
		t.Errorf("PollToken() error = %v, want *OAuthError with code bad_verification_code", err)
	}
}

func TestPollTokenStopsWhenCodeExpiresLocally(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("server was called after the device code expired")
	})
	recordSleeps(c)

	dc := testDeviceCode()
	dc.ExpiresAt = testNow.Add(-time.Second)

	_, err := c.PollToken(context.Background(), dc)
	if !errors.Is(err, ErrDeviceCodeExpired) {
		t.Errorf("PollToken() error = %v, want %v", err, ErrDeviceCodeExpired)
	}
}

func TestPollTokenStopsWhenContextIsCanceled(t *testing.T) {
	c := newTestClient(t, tokenServer(t, "authorization_pending"))
	recordSleeps(c)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // as if the user pressed Ctrl+C

	_, err := c.PollToken(ctx, testDeviceCode())
	if !errors.Is(err, context.Canceled) {
		t.Errorf("PollToken() error = %v, want %v", err, context.Canceled)
	}
}
