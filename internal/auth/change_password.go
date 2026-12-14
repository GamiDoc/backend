package auth

import (
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// ErrSamePassword: the new password is the one already in use.
var ErrSamePassword = errors.New("the new password is the same as the current one")

// ChangePassword sets a new password for the logged-in user after checking the current one,
// and ends their other sessions (keepRefresh is the refresh token of this one).
func (s *Service) ChangePassword(ctx context.Context, userID, current, next, keepRefresh string) error {
	found, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	// A user who signs in only with Google has no password yet: they set one.
	if found.HasPassword() && bcrypt.CompareHashAndPassword([]byte(found.PasswordHash), []byte(current)) != nil {
		return ErrInvalidCredentials
	}
	if err := ValidatePassword(next); err != nil {
		return err
	}
	if current == next {
		return ErrSamePassword
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := s.users.UpdatePassword(ctx, userID, string(hashed)); err != nil {
		return err
	}
	return s.EndSessions(ctx, userID, keepRefresh)
}

// EndSessions logs the user out everywhere except the session of keepRefresh ("" ends
// all): the other refresh tokens are deleted and every access token issued until now is
// refused. The kept session gets a new access token through its refresh token.
func (s *Service) EndSessions(ctx context.Context, userID, keepRefresh string) error {
	if s.refreshStore != nil {
		if err := s.refreshStore.RevokeAllForUser(ctx, userID, keepRefresh); err != nil {
			return err
		}
	}
	if s.blacklist != nil && s.tokens != nil {
		return s.blacklist.RevokeIssuedBefore(ctx, userID, time.Now(), s.tokens.ExpiresIn())
	}
	return nil
}
