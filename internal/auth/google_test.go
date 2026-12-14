package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gamidoc/backend/internal/user"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

const testGoogleClient = "test-client.apps.googleusercontent.com"

// fakeGoogle serves a JWKS with one key and signs ID tokens with it.
type fakeGoogle struct {
	key    *rsa.PrivateKey
	server *httptest.Server
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &fakeGoogle{key: key}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(g.server.Close)
	return g
}

func (g *fakeGoogle) verifier() *GoogleVerifier {
	v := NewGoogleVerifier(testGoogleClient)
	v.CertsURL = g.server.URL
	return v
}

func (g *fakeGoogle) token(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	base := jwt.MapClaims{
		"iss": "https://accounts.google.com", "aud": testGoogleClient, "sub": "google-1",
		"email": "Ada@Example.com", "email_verified": true,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	for k, v := range claims {
		base[k] = v
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, base)
	tok.Header["kid"] = "k1"
	signed, err := tok.SignedString(g.key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestGoogleVerifierRejectsBadTokens(t *testing.T) {
	g := newFakeGoogle(t)
	v := g.verifier()
	ctx := context.Background()

	if id, err := v.Verify(ctx, g.token(t, nil)); err != nil || id.Subject != "google-1" || !id.EmailVerified {
		t.Fatalf("valid token: %+v %v", id, err)
	}
	for name, claims := range map[string]jwt.MapClaims{
		"other audience": {"aud": "someone-else"},
		"expired":        {"exp": time.Now().Add(-time.Hour).Unix()},
		"other issuer":   {"iss": "https://evil.example.com"},
	} {
		if _, err := v.Verify(ctx, g.token(t, claims)); !errors.Is(err, ErrGoogleToken) {
			t.Errorf("%s: want ErrGoogleToken, got %v", name, err)
		}
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"aud": testGoogleClient, "iss": "accounts.google.com", "sub": "x", "email": "a@b.c", "exp": time.Now().Add(time.Hour).Unix()})
	forged.Header["kid"] = "k1"
	signed, _ := forged.SignedString(other)
	if _, err := v.Verify(ctx, signed); !errors.Is(err, ErrGoogleToken) {
		t.Errorf("forged signature: want ErrGoogleToken, got %v", err)
	}
}

func TestLoginWithGoogle(t *testing.T) {
	g := newFakeGoogle(t)
	ctx := context.Background()

	t.Run("disabled without client id", func(t *testing.T) {
		service, _ := newTestService(t)
		service.WithGoogle(NewGoogleVerifier(""))
		if _, err := service.LoginWithGoogle(ctx, g.token(t, nil)); !errors.Is(err, ErrGoogleDisabled) {
			t.Fatalf("want ErrGoogleDisabled, got %v", err)
		}
	})

	t.Run("creates a user without password, then finds it again", func(t *testing.T) {
		service, _ := newTestService(t)
		service.WithGoogle(g.verifier())
		first, err := service.LoginWithGoogle(ctx, g.token(t, nil))
		if err != nil {
			t.Fatal(err)
		}
		if first.User.Email != "ada@example.com" || first.User.HasPassword() || !first.User.Verified() || first.AccessToken == "" {
			t.Fatalf("unexpected user: %+v", first.User)
		}
		// Same Google account, even with a changed email: same user.
		again, err := service.LoginWithGoogle(ctx, g.token(t, jwt.MapClaims{"email": "new@example.com"}))
		if err != nil || again.User.ID != first.User.ID {
			t.Fatalf("second login: %+v %v", again.User, err)
		}
	})

	t.Run("links an existing verified account and keeps its password", func(t *testing.T) {
		service, _ := newTestService(t)
		service.WithGoogle(g.verifier())
		repo := service.users.(*fakeUserRepository)
		hash, _ := bcrypt.GenerateFromPassword([]byte("Password123"), bcrypt.MinCost)
		now := time.Now()
		existing, _ := repo.Create(ctx, user.User{ID: "u1", Email: "ada@example.com", PasswordHash: string(hash), EmailVerifiedAt: &now})
		result, err := service.LoginWithGoogle(ctx, g.token(t, nil))
		if err != nil || result.User.ID != existing.ID || !result.User.HasPassword() {
			t.Fatalf("link: %+v %v", result.User, err)
		}
	})

	t.Run("drops the password of an unconfirmed account with the same email", func(t *testing.T) {
		service, _ := newTestService(t)
		service.WithGoogle(g.verifier())
		repo := service.users.(*fakeUserRepository)
		_, _ = repo.Create(ctx, user.User{ID: "u2", Email: "ada@example.com", PasswordHash: "squatter-hash"})
		result, err := service.LoginWithGoogle(ctx, g.token(t, nil))
		if err != nil || result.User.ID != "u2" || result.User.HasPassword() || !result.User.Verified() {
			t.Fatalf("takeover: %+v %v", result.User, err)
		}
	})

	t.Run("refuses an unverified google email", func(t *testing.T) {
		service, _ := newTestService(t)
		service.WithGoogle(g.verifier())
		if _, err := service.LoginWithGoogle(ctx, g.token(t, jwt.MapClaims{"email_verified": false})); !errors.Is(err, ErrGoogleUnverified) {
			t.Fatalf("want ErrGoogleUnverified, got %v", err)
		}
	})
}

func TestPasswordlessUserSetsPasswordAndDeletesWithEmail(t *testing.T) {
	g := newFakeGoogle(t)
	ctx := context.Background()
	service, _ := newTestService(t)
	service.WithGoogle(g.verifier())
	result, err := service.LoginWithGoogle(ctx, g.token(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	id := result.User.ID

	// No current password to give: a new one is set.
	if err := service.ChangePassword(ctx, id, "", "Newpass123", ""); err != nil {
		t.Fatalf("set password: %v", err)
	}
	if _, err := service.Login(ctx, LoginInput{Email: "ada@example.com", Password: "Newpass123"}); err != nil {
		t.Fatalf("login with new password: %v", err)
	}

	// A user without password confirms the deletion with the email address.
	other, err := service.LoginWithGoogle(ctx, g.token(t, jwt.MapClaims{"sub": "google-2", "email": "bob@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteAccount(ctx, other.User.ID, "wrong@example.com", "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong email: %v", err)
	}
	if err := service.DeleteAccount(ctx, other.User.ID, " BOB@example.com ", "", ""); err != nil {
		t.Fatalf("delete with email: %v", err)
	}
}
