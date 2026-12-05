DROP POLICY session_token_touch ON sessions;
DROP POLICY session_token_read ON sessions;
DROP POLICY session_owner ON sessions;
ALTER TABLE sessions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE sessions DISABLE ROW LEVEL SECURITY;

DROP POLICY user_login ON users;
DROP POLICY user_owner ON users;
ALTER TABLE users NO FORCE ROW LEVEL SECURITY;
ALTER TABLE users DISABLE ROW LEVEL SECURITY;
