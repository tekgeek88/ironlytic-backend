ALTER TABLE users ADD COLUMN deleted_at timestamptz;

-- Keep historical owners distinct. Registration always inserts a new UUID.
CREATE UNIQUE INDEX users_active_email_lower_uq ON users (lower(email)) WHERE deleted_at IS NULL;
DROP INDEX users_email_lower_uq;

-- Even a lookup that omits the active filter must not select a previous
-- account that used this email address.
ALTER POLICY user_login ON users
    USING (deleted_at IS NULL AND lower(email) = NULLIF(current_setting('ironlytic.login_email', true), ''));

-- The existing owner policy still checks ownership of the new row. Only an
-- active row can be changed, so the API cannot reactivate an old identity.
CREATE POLICY active_user_updates ON users AS RESTRICTIVE FOR UPDATE
    USING (deleted_at IS NULL) WITH CHECK (true);
