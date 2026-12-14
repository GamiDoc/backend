package auth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gamidoc/backend/internal/user"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

/* Sign in with Google: the browser gets an ID token (a JWT signed by Google) from Google
   Identity Services and sends it here. The token is checked with Google's public keys:
   signature, issuer, audience (our client id) and expiry. No Google secret is needed. */

var (
	ErrGoogleDisabled     = errors.New("google sign-in is not configured")
	ErrGoogleToken        = errors.New("invalid google token")
	ErrGoogleUnverified   = errors.New("the google account email is not verified")
	errGoogleKeyNotFound  = errors.New("google signing key not found")
	googleCertsURL        = "https://www.googleapis.com/oauth2/v3/certs"
	googleIssuers         = map[string]bool{"accounts.google.com": true, "https://accounts.google.com": true}
	googleKeysDefaultLife = time.Hour
)

// GoogleIdentity is what GamiDoc uses of a verified Google ID token.
type GoogleIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
}

// GoogleVerifier checks Google ID tokens issued for one client id.
type GoogleVerifier struct {
	ClientID string
	CertsURL string
	Client   *http.Client

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	expires time.Time
}

func NewGoogleVerifier(clientID string) *GoogleVerifier {
	return &GoogleVerifier{
		ClientID: strings.TrimSpace(clientID),
		CertsURL: googleCertsURL,
		Client:   &http.Client{Timeout: 10 * time.Second},
	}
}

type googleClaims struct {
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"` // bool, or "true" in older tokens
	jwt.RegisteredClaims
}

func (v *GoogleVerifier) Verify(ctx context.Context, credential string) (GoogleIdentity, error) {
	var claims googleClaims
	_, err := jwt.ParseWithClaims(credential, &claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.key(ctx, kid)
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithAudience(v.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil {
		return GoogleIdentity{}, fmt.Errorf("%w: %v", ErrGoogleToken, err)
	}
	if !googleIssuers[claims.Issuer] || claims.Subject == "" || claims.Email == "" {
		return GoogleIdentity{}, ErrGoogleToken
	}
	verified := false
	switch value := claims.EmailVerified.(type) {
	case bool:
		verified = value
	case string:
		verified = value == "true"
	}
	return GoogleIdentity{Subject: claims.Subject, Email: claims.Email, EmailVerified: verified}, nil
}

// key returns Google's public key kid, from the cached set (refreshed when expired or when
// the kid is unknown, since Google rotates its keys).
func (v *GoogleVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if key, ok := v.keys[kid]; ok && time.Now().Before(v.expires) {
		return key, nil
	}
	if err := v.refresh(ctx); err != nil {
		return nil, err
	}
	if key, ok := v.keys[kid]; ok {
		return key, nil
	}
	return nil, errGoogleKeyNotFound
}

func (v *GoogleVerifier) refresh(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.CertsURL, nil)
	if err != nil {
		return err
	}
	resp, err := v.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("google certs: status %d", resp.StatusCode)
	}
	var body struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range body.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return errors.New("google certs: no keys")
	}
	v.keys = keys
	v.expires = time.Now().Add(cacheLife(resp.Header.Get("Cache-Control")))
	return nil
}

// cacheLife reads max-age from Cache-Control (Google sets it to some hours).
func cacheLife(header string) time.Duration {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if seconds, ok := strings.CutPrefix(part, "max-age="); ok {
			var n int
			if _, err := fmt.Sscanf(seconds, "%d", &n); err == nil && n > 0 {
				return time.Duration(n) * time.Second
			}
		}
	}
	return googleKeysDefaultLife
}

// googleUsers is the part of the user repository needed by Google sign-in.
type googleUsers interface {
	FindByGoogleSub(ctx context.Context, sub string) (user.User, error)
	LinkGoogle(ctx context.Context, id, sub string) error
}

// WithGoogle enables Google sign-in for clientID ("" leaves it off).
func (s *Service) WithGoogle(verifier *GoogleVerifier) *Service {
	if verifier != nil && verifier.ClientID != "" {
		s.google = verifier
	}
	return s
}

// GoogleClientID is the client id the browser needs ("" when Google sign-in is off).
func (s *Service) GoogleClientID() string {
	if s.google == nil {
		return ""
	}
	return s.google.ClientID
}

// LoginWithGoogle signs in with a Google ID token: the user linked to the Google account,
// else the user with the same (Google-verified) email, which gets linked, else a new user
// without password.
func (s *Service) LoginWithGoogle(ctx context.Context, credential string) (AuthResult, error) {
	linked, ok := s.users.(googleUsers)
	if s.google == nil || !ok {
		return AuthResult{}, ErrGoogleDisabled
	}
	identity, err := s.google.Verify(ctx, credential)
	if err != nil {
		return AuthResult{}, err
	}
	if !identity.EmailVerified {
		return AuthResult{}, ErrGoogleUnverified
	}

	found, err := linked.FindByGoogleSub(ctx, identity.Subject)
	if err == nil {
		return s.issueTokens(ctx, found)
	}
	if !errors.Is(err, user.ErrUserNotFound) {
		return AuthResult{}, err
	}

	email := strings.TrimSpace(strings.ToLower(identity.Email))
	found, err = s.users.FindByEmail(ctx, email)
	switch {
	case err == nil:
		// An account never confirmed may have been created by someone else with this
		// address: its password is dropped, so only the owner of the address gets in.
		if !found.Verified() && found.PasswordHash != "" {
			if err := s.users.UpdatePassword(ctx, found.ID, ""); err != nil {
				return AuthResult{}, err
			}
		}
	case errors.Is(err, user.ErrUserNotFound):
		if found, err = s.users.Create(ctx, user.User{ID: uuid.NewString(), Email: email}); err != nil {
			return AuthResult{}, err
		}
	default:
		return AuthResult{}, err
	}
	if err := linked.LinkGoogle(ctx, found.ID, identity.Subject); err != nil {
		return AuthResult{}, err
	}
	if found, err = s.users.FindByID(ctx, found.ID); err != nil {
		return AuthResult{}, err
	}
	return s.issueTokens(ctx, found)
}
