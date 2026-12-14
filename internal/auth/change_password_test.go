package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestChangePassword(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	registered, err := service.Register(ctx, RegisterInput{Email: "change@example.com", Password: "Password123"})
	if err != nil {
		t.Fatal(err)
	}
	id := registered.User.ID

	if err := service.ChangePassword(ctx, id, "Wrong1234", "Newpass123", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current password: got %v", err)
	}
	if err := service.ChangePassword(ctx, id, "Password123", "short", ""); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("weak new password: got %v", err)
	}
	if err := service.ChangePassword(ctx, id, "Password123", "Password123", ""); !errors.Is(err, ErrSamePassword) {
		t.Fatalf("same password: got %v", err)
	}
	if err := service.ChangePassword(ctx, id, "Password123", "Newpass123", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Login(ctx, LoginInput{Email: "change@example.com", Password: "Password123"}); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still works: %v", err)
	}
	if _, err := service.Login(ctx, LoginInput{Email: "change@example.com", Password: "Newpass123"}); err != nil {
		t.Fatalf("new password refused: %v", err)
	}
}

func TestChangePasswordEndsOtherSessions(t *testing.T) {
	ctx := context.Background()
	service, tokens := newTestService(t)
	if _, err := service.Register(ctx, RegisterInput{Email: "sessions@example.com", Password: "Password123"}); err != nil {
		t.Fatal(err)
	}
	login := func() AuthResult {
		t.Helper()
		result, err := service.Login(ctx, LoginInput{Email: "sessions@example.com", Password: "Password123"})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	other, current, third := login(), login(), login()
	userID := current.User.ID

	// Access tokens issued in an earlier second than the change are the ones refused.
	time.Sleep(1100 * time.Millisecond)
	if err := service.ChangePassword(ctx, userID, "Password123", "Newpass123", current.RefreshToken); err != nil {
		t.Fatal(err)
	}

	for name, session := range map[string]AuthResult{"other": other, "third": third} {
		if _, err := service.Refresh(ctx, session.RefreshToken); err == nil {
			t.Fatalf("%s session can still refresh", name)
		}
	}
	claims, err := tokens.Parse(other.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if revoked, _ := service.blacklist.IsRevoked(ctx, claims.ID, userID, claims.IssuedAt.Time); !revoked {
		t.Fatal("an access token issued before the change is still accepted")
	}

	// The current session goes on: its refresh token gives a new, accepted access token.
	renewed, err := service.Refresh(ctx, current.RefreshToken)
	if err != nil {
		t.Fatalf("current session ended: %v", err)
	}
	claims, _ = tokens.Parse(renewed.AccessToken)
	if revoked, _ := service.blacklist.IsRevoked(ctx, claims.ID, userID, claims.IssuedAt.Time); revoked {
		t.Fatal("the renewed access token is refused")
	}

	// Ending all sessions (password reset) leaves none.
	if err := service.EndSessions(ctx, userID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Refresh(ctx, renewed.RefreshToken); err == nil {
		t.Fatal("a session survived EndSessions without a kept token")
	}
}
