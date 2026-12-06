-- Run once as the PostgreSQL administrator, connected to postgres on the chosen production host.
\set ON_ERROR_STOP on
BEGIN;
DO $$
BEGIN
  IF current_database() <> 'postgres' OR EXISTS (SELECT FROM pg_database WHERE datname = 'ironlytic_production')
     OR EXISTS (SELECT FROM pg_roles WHERE rolname IN ('ironlytic_production_owner', 'ironlytic_production_app')) THEN
    RAISE EXCEPTION 'Fresh production bootstrap requires unused database and role names on the target server';
  END IF;
END $$;
CREATE ROLE ironlytic_production_owner LOGIN NOINHERIT;
CREATE ROLE ironlytic_production_app LOGIN NOINHERIT;
COMMIT;

CREATE DATABASE ironlytic_production WITH OWNER ironlytic_production_owner TEMPLATE template0;
\connect ironlytic_production
BEGIN;
REVOKE ALL ON DATABASE ironlytic_production FROM PUBLIC;
GRANT CONNECT ON DATABASE ironlytic_production TO ironlytic_production_app;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
COMMENT ON DATABASE ironlytic_production IS 'ironlytic/production/v1';
COMMIT;
