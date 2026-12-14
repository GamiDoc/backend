-- Sign in with Google: the Google account (its stable "sub" id) linked to a user.
-- Users who only sign in with Google have an empty password_hash.
ALTER TABLE users ADD COLUMN IF NOT EXISTS google_sub TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_google_sub ON users(google_sub) WHERE google_sub IS NOT NULL;
