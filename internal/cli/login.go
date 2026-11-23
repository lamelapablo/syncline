package cli

import (
	"context"
	"fmt"

	"github.com/lamelapablo/syncline/internal/auth"
)

// Authenticator signs the user in with the device code flow.
// *auth.Client implements it.
type Authenticator interface {
	RequestDeviceCode(ctx context.Context) (auth.DeviceCode, error)
	PollToken(ctx context.Context, dc auth.DeviceCode) (auth.Token, error)
}

// TokenSaver persists the token obtained at sign-in.
// *auth.FileStore implements it.
type TokenSaver interface {
	Save(tok auth.Token) error
}

func (a *App) runLogin(ctx context.Context, args []string) int {
	if len(args) > 0 {
		fmt.Fprintln(a.Stderr, "login: too many arguments")
		return ExitUsage
	}

	if err := a.login(ctx); err != nil {
		return a.fail(ctx, "login", err)
	}
	fmt.Fprintln(a.Stdout, "Signed in.")
	return ExitOK
}

func (a *App) login(ctx context.Context) error {
	dc, err := a.Auth.RequestDeviceCode(ctx)
	if err != nil {
		return err
	}

	fmt.Fprintf(a.Stdout, "To sign in, open %s and enter the code %s\n",
		dc.VerificationURI, dc.UserCode)
	fmt.Fprintln(a.Stdout, "Waiting for you to sign in...")

	tok, err := a.Auth.PollToken(ctx, dc)
	if err != nil {
		return err
	}
	return a.Tokens.Save(tok)
}
