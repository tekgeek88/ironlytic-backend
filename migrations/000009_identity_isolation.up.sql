ALTER TABLE users ENABLE ROW LEVEL SECURITY;
ALTER TABLE users FORCE ROW LEVEL SECURITY;
CREATE POLICY user_owner ON users
    USING (id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid)
    WITH CHECK (id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid);
-- Sign-in must look up one account before an owner is known.
CREATE POLICY user_login ON users FOR SELECT
    USING (lower(email) = NULLIF(current_setting('ironlytic.login_email', true), ''));

ALTER TABLE sessions ENABLE ROW LEVEL SECURITY;
ALTER TABLE sessions FORCE ROW LEVEL SECURITY;
CREATE POLICY session_owner ON sessions
    USING (user_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid)
    WITH CHECK (user_id = NULLIF(current_setting('ironlytic.owner_id', true), '')::uuid);
-- Token lookup, expiry checks and revocation begin before the session's owner is known.
CREATE POLICY session_token_read ON sessions FOR SELECT
    USING (token_hash = NULLIF(current_setting('ironlytic.token_hash', true), ''));
CREATE POLICY session_token_touch ON sessions FOR UPDATE
    USING (token_hash = NULLIF(current_setting('ironlytic.token_hash', true), ''))
    WITH CHECK (token_hash = NULLIF(current_setting('ironlytic.token_hash', true), ''));
