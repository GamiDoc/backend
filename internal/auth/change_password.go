package auth

import (
	"context"
	"errors"

	"golang.org/x/crypto/bcrypt"
)

// ErrSamePassword: the new password is the one already in use.
var ErrSamePassword = errors.New("the new password is the same as the current one")

// ChangePassword sets a new password for the logged-in user after checking the current one.
func (s *Service) ChangePassword(ctx context.Context, userID, current, next string) error {
	found, err := s.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(found.PasswordHash), []byte(current)) != nil {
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
	return s.users.UpdatePassword(ctx, userID, string(hashed))
}
