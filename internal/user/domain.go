package user

import (
	"encoding/json"
	"time"
)

type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	// EmailVerifiedAt is nil until the user opens the link of the verification email.
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`
}

// Verified reports whether the user confirmed their email address.
func (u User) Verified() bool {
	return u.EmailVerifiedAt != nil
}

// HasPassword is false for users who only sign in with Google.
func (u User) HasPassword() bool {
	return u.PasswordHash != ""
}

// MarshalJSON adds has_password, so the client knows whether to ask for the current
// password (change password, delete account).
func (u User) MarshalJSON() ([]byte, error) {
	type plain User
	return json.Marshal(struct {
		plain
		HasPassword bool `json:"has_password"`
	}{plain(u), u.HasPassword()})
}
