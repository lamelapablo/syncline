package auth

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// DeviceCode is the server's answer to a device authorization request. The
// user signs in by opening VerificationURI and entering UserCode, while the
// app polls for a token using DeviceCode.
type DeviceCode struct {
	DeviceCode      string
	UserCode        string
	VerificationURI string
	Interval        time.Duration // minimum wait between polls
	ExpiresAt       time.Time     // after this, the codes are no longer valid
}

// deviceCodeResponse is the JSON wire format of the device code response.
type deviceCodeResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"` // seconds
	Interval        int    `json:"interval"`   // seconds
}

// RequestDeviceCode starts the device code flow.
func (c *Client) RequestDeviceCode(ctx context.Context) (DeviceCode, error) {
	form := url.Values{
		"client_id": {c.ClientID},
		"scope":     {Scope},
	}

	var resp deviceCodeResponse
	if err := c.postForm(ctx, "devicecode", form, &resp); err != nil {
		return DeviceCode{}, fmt.Errorf("requesting device code: %w", err)
	}

	return DeviceCode{
		DeviceCode:      resp.DeviceCode,
		UserCode:        resp.UserCode,
		VerificationURI: resp.VerificationURI,
		Interval:        time.Duration(resp.Interval) * time.Second,
		ExpiresAt:       c.clock().Add(time.Duration(resp.ExpiresIn) * time.Second),
	}, nil
}
