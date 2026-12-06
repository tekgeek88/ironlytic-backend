-- Keep one bounded, digest-only recovery record per account. A new email
-- supersedes the previous link. Keep the issuance budget after redemption.
CREATE TABLE password_resets (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token_hash text UNIQUE NOT NULL CHECK (token_hash ~ '^[0-9a-f]{64}$'),
    issued_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at > issued_at),
    consumed_at timestamptz,
    window_started_at timestamptz NOT NULL,
    request_count integer NOT NULL CHECK (request_count BETWEEN 1 AND 4)
);

ALTER TABLE password_resets ENABLE ROW LEVEL SECURITY;
ALTER TABLE password_resets FORCE ROW LEVEL SECURITY;
CREATE POLICY reset_owner ON password_resets
    USING (user_id = nullif(current_setting('ironlytic.owner_id', true), '')::uuid)
    WITH CHECK (user_id = nullif(current_setting('ironlytic.owner_id', true), '')::uuid);
CREATE POLICY reset_lookup ON password_resets FOR SELECT
    USING (token_hash = nullif(current_setting('ironlytic.reset_hash', true), ''));
