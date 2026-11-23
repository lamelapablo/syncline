package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lamelapablo/syncline/internal/auth"
)

// fakeAuth is an Authenticator that returns canned results.
type fakeAuth struct {
	deviceCode    auth.DeviceCode
	deviceCodeErr error
	token         auth.Token
	pollErr       error

	polledWith *auth.DeviceCode // the device code PollToken received, if called
}

func (f *fakeAuth) RequestDeviceCode(ctx context.Context) (auth.DeviceCode, error) {
	return f.deviceCode, f.deviceCodeErr
}

func (f *fakeAuth) PollToken(ctx context.Context, dc auth.DeviceCode) (auth.Token, error) {
	f.polledWith = &dc
	return f.token, f.pollErr
}

// fakeTokenStore is a TokenSaver that remembers what it saved.
type fakeTokenStore struct {
	saved   *auth.Token
	saveErr error
}

func (f *fakeTokenStore) Save(tok auth.Token) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = &tok
	return nil
}

var (
	testDeviceCode = auth.DeviceCode{
		DeviceCode:      "the-device-code",
		UserCode:        "ABCD-1234",
		VerificationURI: "https://microsoft.com/devicelogin",
		Interval:        5 * time.Second,
	}
	testToken = auth.Token{AccessToken: "the-access-token", RefreshToken: "the-refresh-token"}
)

func TestLoginSuccess(t *testing.T) {
	fa := &fakeAuth{deviceCode: testDeviceCode, token: testToken}
	store := &fakeTokenStore{}
	var stdout, stderr bytes.Buffer
	app := &App{Stdout: &stdout, Stderr: &stderr, Auth: fa, Tokens: store}

	code := app.Run(context.Background(), []string{"login"})

	if code != ExitOK {
		t.Errorf("exit code = %d, want %d; stderr: %s", code, ExitOK, stderr.String())
	}
	for _, want := range []string{"https://microsoft.com/devicelogin", "ABCD-1234", "Signed in"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want it to contain %q", stdout.String(), want)
		}
	}
	if fa.polledWith == nil || *fa.polledWith != testDeviceCode {
		t.Errorf("PollToken received %+v, want %+v", fa.polledWith, testDeviceCode)
	}
	if store.saved == nil || *store.saved != testToken {
		t.Errorf("saved token = %+v, want %+v", store.saved, testToken)
	}
}

func TestLoginFailures(t *testing.T) {
	tests := []struct {
		name       string
		auth       *fakeAuth
		store      *fakeTokenStore
		wantStderr string
	}{
		{
			name:       "device code request fails",
			auth:       &fakeAuth{deviceCodeErr: errors.New("network is down")},
			store:      &fakeTokenStore{},
			wantStderr: "login: network is down",
		},
		{
			name:       "user declines",
			auth:       &fakeAuth{deviceCode: testDeviceCode, pollErr: auth.ErrAuthorizationDeclined},
			store:      &fakeTokenStore{},
			wantStderr: "login: sign-in was declined",
		},
		{
			name:       "token cannot be saved",
			auth:       &fakeAuth{deviceCode: testDeviceCode, token: testToken},
			store:      &fakeTokenStore{saveErr: errors.New("disk full")},
			wantStderr: "login: disk full",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := &App{Stdout: &stdout, Stderr: &stderr, Auth: tt.auth, Tokens: tt.store}

			code := app.Run(context.Background(), []string{"login"})

			if code != ExitError {
				t.Errorf("exit code = %d, want %d", code, ExitError)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
			if strings.Contains(stdout.String(), "Signed in") {
				t.Errorf("stdout = %q, must not report success", stdout.String())
			}
		})
	}
}

func TestLoginRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := &App{Stdout: &stdout, Stderr: &stderr, Auth: &fakeAuth{}, Tokens: &fakeTokenStore{}}

	code := app.Run(context.Background(), []string{"login", "extra"})

	if code != ExitUsage {
		t.Errorf("exit code = %d, want %d", code, ExitUsage)
	}
	if !strings.Contains(stderr.String(), "login: too many arguments") {
		t.Errorf("stderr = %q, want a too-many-arguments error", stderr.String())
	}
}

func TestLoginCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // as if the user pressed Ctrl+C while waiting
	fa := &fakeAuth{
		deviceCode: testDeviceCode,
		pollErr:    errors.New(`Post "https://login.microsoftonline.com/...": context canceled`),
	}
	var stdout, stderr bytes.Buffer
	app := &App{Stdout: &stdout, Stderr: &stderr, Auth: fa, Tokens: &fakeTokenStore{}}

	code := app.Run(ctx, []string{"login"})

	if code != ExitError {
		t.Errorf("exit code = %d, want %d", code, ExitError)
	}
	if got, want := stderr.String(), "login: canceled\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
