package graph

import (
	"context"
	"fmt"
)

// User is the signed-in Microsoft account.
type User struct {
	ID                string `json:"id"`
	DisplayName       string `json:"displayName"`
	UserPrincipalName string `json:"userPrincipalName"` // the sign-in name, usually an email address
}

// Me returns the signed-in user.
func (c *Client) Me(ctx context.Context) (User, error) {
	var u User
	if err := c.get(ctx, "/me", &u); err != nil {
		return User{}, fmt.Errorf("getting signed-in user: %w", err)
	}
	return u, nil
}
