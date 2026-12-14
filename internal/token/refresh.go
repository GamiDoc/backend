package token

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

var (
	ErrRefreshTokenNotFound = errors.New("refresh token not found")
	ErrRefreshTokenExpired  = errors.New("refresh token expired")
)

type RefreshStore struct {
	redis *goredis.Client
	ttl   time.Duration
}

func NewRefreshStore(redis *goredis.Client, ttl time.Duration) *RefreshStore {
	return &RefreshStore{redis: redis, ttl: ttl}
}

func (s *RefreshStore) TTL() time.Duration {
	return s.ttl
}

// GenerateAndStore creates a new opaque refresh token, stores it in Redis keyed
// to the userID, and returns the token string.
func (s *RefreshStore) GenerateAndStore(ctx context.Context, userID string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tokenStr := hex.EncodeToString(b)

	// The token, and its place in the list of the user's sessions (so that they can all
	// be ended at once). The list lives as long as its newest token.
	pipe := s.redis.TxPipeline()
	pipe.Set(ctx, refreshKey(tokenStr), userID, s.ttl)
	pipe.SAdd(ctx, userSessionsKey(userID), tokenStr)
	pipe.Expire(ctx, userSessionsKey(userID), s.ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", err
	}

	return tokenStr, nil
}

// Validate looks up the refresh token and returns the associated userID.
func (s *RefreshStore) Validate(ctx context.Context, tokenStr string) (string, error) {
	key := refreshKey(tokenStr)
	userID, err := s.redis.Get(ctx, key).Result()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return "", ErrRefreshTokenNotFound
		}
		return "", err
	}
	return userID, nil
}

// Revoke deletes a refresh token from Redis.
func (s *RefreshStore) Revoke(ctx context.Context, tokenStr string) error {
	key := refreshKey(tokenStr)
	userID, err := s.redis.Get(ctx, key).Result()
	if err != nil && !errors.Is(err, goredis.Nil) {
		return err
	}
	pipe := s.redis.TxPipeline()
	pipe.Del(ctx, key)
	if userID != "" {
		pipe.SRem(ctx, userSessionsKey(userID), tokenStr)
	}
	_, err = pipe.Exec(ctx)
	return err
}

// RevokeAllForUser ends every session of the user except the one of keep ("" ends all):
// their refresh tokens stop working.
func (s *RefreshStore) RevokeAllForUser(ctx context.Context, userID, keep string) error {
	tokens, err := s.redis.SMembers(ctx, userSessionsKey(userID)).Result()
	if err != nil {
		return err
	}
	pipe := s.redis.TxPipeline()
	for _, tokenStr := range tokens {
		if tokenStr == keep {
			continue
		}
		pipe.Del(ctx, refreshKey(tokenStr))
		pipe.SRem(ctx, userSessionsKey(userID), tokenStr)
	}
	_, err = pipe.Exec(ctx)
	return err
}

func refreshKey(token string) string {
	return "refresh:" + token
}

func userSessionsKey(userID string) string {
	return "user_sessions:" + userID
}
