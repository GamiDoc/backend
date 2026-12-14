-- A user's own AI provider key (OpenRouter). The key is stored encrypted (AES-256-GCM,
-- the user id as additional data); only its last 4 characters are kept in clear.
CREATE TABLE IF NOT EXISTS user_ai_keys (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    key_ciphertext BYTEA NOT NULL,
    key_nonce BYTEA NOT NULL,
    key_last4 TEXT NOT NULL,
    paused BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
