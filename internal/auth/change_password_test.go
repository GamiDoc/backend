package auth

import (
	"context"
	"errors"
	"testing"
)

func TestChangePassword(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	registered, err := service.Register(ctx, RegisterInput{Email: "change@example.com", Password: "Password123"})
	if err != nil {
		t.Fatal(err)
	}
	id := registered.User.ID

	if err := service.ChangePassword(ctx, id, "Wrong1234", "Newpass123"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current password: got %v", err)
	}
	if err := service.ChangePassword(ctx, id, "Password123", "short"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("weak new password: got %v", err)
	}
	if err := service.ChangePassword(ctx, id, "Password123", "Password123"); !errors.Is(err, ErrSamePassword) {
		t.Fatalf("same password: got %v", err)
	}
	if err := service.ChangePassword(ctx, id, "Password123", "Newpass123"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Login(ctx, LoginInput{Email: "change@example.com", Password: "Password123"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still works: %v", err)
	}
	if _, err := service.Login(ctx, LoginInput{Email: "change@example.com", Password: "Newpass123"}); err != nil {
		t.Fatalf("new password refused: %v", err)
	}
}
