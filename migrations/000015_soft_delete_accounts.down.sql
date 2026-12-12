-- Dropping deleted_at would silently reopen closed accounts, even if no
-- address has been reused. Check all owners under the ALTER TABLE lock.
ALTER TABLE users NO FORCE ROW LEVEL SECURITY;
DO $$
BEGIN
    IF EXISTS (SELECT FROM users WHERE deleted_at IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot roll back soft deletion while closed accounts exist';
    END IF;
END $$;
ALTER TABLE users FORCE ROW LEVEL SECURITY;

DROP POLICY active_user_updates ON users;
ALTER POLICY user_login ON users
    USING (lower(email) = NULLIF(current_setting('ironlytic.login_email', true), ''));
CREATE UNIQUE INDEX users_email_lower_uq ON users (lower(email));
DROP INDEX users_active_email_lower_uq;
ALTER TABLE users DROP COLUMN deleted_at;
