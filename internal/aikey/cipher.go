package aikey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
)

// MinSecretLength is the shortest accepted encryption secret (AI_KEY_ENCRYPTION_SECRET).
// Generate one with: openssl rand -base64 32
const MinSecretLength = 32

// ErrNoSecret: the server has no encryption secret, so user keys cannot be stored.
var ErrNoSecret = errors.New("ai key encryption secret not configured")

// Cipher encrypts user keys with AES-256-GCM. The 256-bit key is the SHA-256 of the
// server secret; the user id is the additional data, so a ciphertext copied to another
// user's row does not decrypt.
type Cipher struct {
	aead cipher.AEAD
}

func NewCipher(secret string) (*Cipher, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, ErrNoSecret
	}
	if len(secret) < MinSecretLength {
		return nil, errors.New("AI_KEY_ENCRYPTION_SECRET must be at least 32 characters")
	}
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// Seal encrypts plaintext for userID with a fresh random nonce.
func (c *Cipher) Seal(userID, plaintext string) (ciphertext, nonce []byte, err error) {
	nonce = make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return c.aead.Seal(nil, nonce, []byte(plaintext), []byte(userID)), nonce, nil
}

// Open decrypts a key sealed for userID.
func (c *Cipher) Open(userID string, ciphertext, nonce []byte) (string, error) {
	if len(nonce) != c.aead.NonceSize() {
		return "", errors.New("invalid nonce")
	}
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, []byte(userID))
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}
