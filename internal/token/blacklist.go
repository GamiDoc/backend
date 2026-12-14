package token

import (
	"context"
	"errors"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type Blacklist struct {
	redis *goredis.Client
}

func NewBlacklist(redis *goredis.Client) *Blacklist {
	return &Blacklist{redis: redis}
}

// Add blacklists a JWT ID until its natural expiry time.
func (bl *Blacklist) Add(ctx context.Context, jti string, expiresAt time.Time) error {
	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return nil // already expired, nothing to blacklist
	}
	return bl.redis.Set(ctx, blacklistKey(jti), "1", ttl).Err()
}

// IsBlacklisted returns true if the jti has been revoked.
func (bl *Blacklist) IsBlacklisted(ctx context.Context, jti string) (bool, error) {
	_, err := bl.redis.Get(ctx, blacklistKey(jti)).Result()
	if err != nil {
		if errors.Is(err, goredis.Nil) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// RevokeIssuedBefore rejects the user's access tokens issued before cutoff (all their
// sessions at that moment). It is kept for ttl, the lifetime of an access token.
func (bl *Blacklist) RevokeIssuedBefore(ctx context.Context, userID string, cutoff time.Time, ttl time.Duration) error {
	return bl.redis.Set(ctx, revokedBeforeKey(userID), cutoff.Unix(), ttl).Err()
}

// IsRevoked reports whether an access token was revoked: by its jti, or because the
// user ended their sessions after it was issued. One round trip.
func (bl *Blacklist) IsRevoked(ctx context.Context, jti, userID string, issuedAt time.Time) (bool, error) {
	values, err := bl.redis.MGet(ctx, blacklistKey(jti), revokedBeforeKey(userID)).Result()
	if err != nil {
		return false, err
	}
	if values[0] != nil {
		return true, nil
	}
	if cutoff, ok := values[1].(string); ok {
		seconds, err := strconv.ParseInt(cutoff, 10, 64)
		if err == nil && issuedAt.Unix() < seconds {
			return true, nil
		}
	}
	return false, nil
}

func revokedBeforeKey(userID string) string {
	return "revoked_before:" + userID
}

func blacklistKey(jti string) string {
	return "blacklist:" + jti
}
