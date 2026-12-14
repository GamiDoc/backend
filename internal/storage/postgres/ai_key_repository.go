package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/gamidoc/backend/internal/aikey"
)

type AIKeyRepository struct {
	db *DB
}

func NewAIKeyRepository(db *DB) *AIKeyRepository {
	return &AIKeyRepository{db: db}
}

func (r *AIKeyRepository) Get(ctx context.Context, userID string) (aikey.StoredKey, error) {
	row := r.db.sql.QueryRowContext(ctx, `
		SELECT user_id, provider, model, key_ciphertext, key_nonce, key_last4, paused, created_at, updated_at
		FROM user_ai_keys
		WHERE user_id = $1
	`, userID)
	var key aikey.StoredKey
	err := row.Scan(&key.UserID, &key.Provider, &key.Model, &key.Ciphertext, &key.Nonce, &key.Last4, &key.Paused, &key.CreatedAt, &key.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return aikey.StoredKey{}, aikey.ErrNotFound
	}
	return key, err
}

func (r *AIKeyRepository) Upsert(ctx context.Context, key aikey.StoredKey) error {
	_, err := r.db.sql.ExecContext(ctx, `
		INSERT INTO user_ai_keys (user_id, provider, model, key_ciphertext, key_nonce, key_last4, paused)
		VALUES ($1, $2, $3, $4, $5, $6, FALSE)
		ON CONFLICT (user_id) DO UPDATE SET
			provider = EXCLUDED.provider,
			model = EXCLUDED.model,
			key_ciphertext = EXCLUDED.key_ciphertext,
			key_nonce = EXCLUDED.key_nonce,
			key_last4 = EXCLUDED.key_last4,
			paused = FALSE,
			updated_at = NOW()
	`, key.UserID, key.Provider, key.Model, key.Ciphertext, key.Nonce, key.Last4)
	return err
}

func (r *AIKeyRepository) Update(ctx context.Context, userID string, model string, paused bool) error {
	result, err := r.db.sql.ExecContext(ctx, `
		UPDATE user_ai_keys SET model = $2, paused = $3, updated_at = NOW()
		WHERE user_id = $1
	`, userID, model, paused)
	if err != nil {
		return err
	}
	if rows, _ := result.RowsAffected(); rows == 0 {
		return aikey.ErrNotFound
	}
	return nil
}

func (r *AIKeyRepository) Delete(ctx context.Context, userID string) error {
	_, err := r.db.sql.ExecContext(ctx, `DELETE FROM user_ai_keys WHERE user_id = $1`, userID)
	return err
}
