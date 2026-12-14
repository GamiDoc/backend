package ai

import (
	"context"
	"errors"
)

// Credentials are a user's own provider key and chosen model. A request whose context
// carries them is sent with that key instead of the server's one.
type Credentials struct {
	APIKey string
	Model  string
}

// ErrUserKeyRejected: the provider refused the user's own key (invalid, revoked or
// without credit). The server's key is not used in its place.
var ErrUserKeyRejected = errors.New("the provider refused the user's api key")

// ErrUserKeyLimited: the provider answered 429 to the user's own key (its daily limit, or a
// busy free model).
var ErrUserKeyLimited = errors.New("the user's api key reached its limit")

// UsesOwnKey reports whether err comes from a problem with the user's own key.
func UsesOwnKey(err error) bool {
	return errors.Is(err, ErrUserKeyRejected) || errors.Is(err, ErrUserKeyLimited)
}

// OwnKeyMessage is the text shown to the user for a failure of their own key ("" when the
// error has another cause).
func OwnKeyMessage(err error) string {
	switch {
	case errors.Is(err, ErrUserKeyRejected):
		return "your OpenRouter key was refused: check it or pause it in your profile"
	case errors.Is(err, ErrUserKeyLimited):
		return "your OpenRouter key is rate-limited right now (free models are often busy): try again later or pause it in your profile"
	}
	return ""
}

type credentialsKey struct{}

// WithCredentials makes the AI calls made with ctx use the user's own key.
func WithCredentials(ctx context.Context, credentials Credentials) context.Context {
	if credentials.APIKey == "" {
		return ctx
	}
	return context.WithValue(ctx, credentialsKey{}, credentials)
}

// CredentialSource finds the credentials for the call made with ctx (e.g. the key of the
// logged-in user); ok is false when the server's key is to be used.
type CredentialSource func(ctx context.Context) (credentials Credentials, ok bool)

type credentialSourceKey struct{}

// WithCredentialSource lets every AI call made with ctx (or a context derived from it)
// look up its credentials when it is sent: a key paused or removed meanwhile is not used.
func WithCredentialSource(ctx context.Context, source CredentialSource) context.Context {
	return context.WithValue(ctx, credentialSourceKey{}, source)
}

func credentialsFrom(ctx context.Context) (Credentials, bool) {
	if credentials, ok := ctx.Value(credentialsKey{}).(Credentials); ok && credentials.APIKey != "" {
		return credentials, true
	}
	if source, ok := ctx.Value(credentialSourceKey{}).(CredentialSource); ok && source != nil {
		if credentials, ok := source(ctx); ok && credentials.APIKey != "" {
			return credentials, true
		}
	}
	return Credentials{}, false
}
