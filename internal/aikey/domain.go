package aikey

import (
	"context"
	"errors"
	"time"
)

// ProviderOpenRouter is the only provider of user keys for now.
const ProviderOpenRouter = "openrouter"

var ErrNotFound = errors.New("no ai key for this user")

// StoredKey is the row of a user's key: the key itself only encrypted.
type StoredKey struct {
	UserID     string
	Provider   string
	Model      string
	Ciphertext []byte
	Nonce      []byte
	Last4      string
	Paused     bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type Repository interface {
	Get(ctx context.Context, userID string) (StoredKey, error)
	// Upsert saves the key, replacing the previous one (a new key starts active).
	Upsert(ctx context.Context, key StoredKey) error
	Update(ctx context.Context, userID string, model string, paused bool) error
	Delete(ctx context.Context, userID string) error
}

// Status is what the client may know about a user's key: never the key itself.
type Status struct {
	Configured bool   `json:"configured"`
	Provider   string `json:"provider,omitempty"`
	Model      string `json:"model,omitempty"`
	Last4      string `json:"last4,omitempty"`
	Paused     bool   `json:"paused"`
	// Unreadable: the stored key cannot be decrypted (e.g. the server secret changed), so
	// the server key is used until the user enters theirs again.
	Unreadable bool       `json:"unreadable"`
	UpdatedAt  *time.Time `json:"updatedAt,omitempty"`
	// Models the user may choose (decided by the server).
	Models []string `json:"models"`
	// Available is false when the server cannot store keys (no encryption secret).
	Available bool `json:"available"`
}
