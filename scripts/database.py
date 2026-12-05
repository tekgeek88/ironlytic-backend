"""Local PostgreSQL provisioning. The API environment and schema-owner secrets are separate."""

import os
from pathlib import Path
import re
import secrets
import shlex
import subprocess
import sys
import tempfile
from urllib.parse import quote

ROOT = Path(__file__).resolve().parents[1]
API_ENV = ROOT / ".env.development"
ADMIN_ENV = ROOT / ".env.db-admin"
GRANTS = ROOT / "scripts/runtime-grants.sql"


def read_settings(path):
    settings = {}
    if path.exists():
        for line in path.read_text().splitlines():
            if line.strip() and not line.lstrip().startswith("#") and "=" in line:
                key, value = line.split("=", 1)
                words = shlex.split(value, comments=True)
                settings[key.strip()] = words[0] if words else ""
    return settings


def write_private(path, data):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as out:
        out.write(data)
    os.replace(out.name, path)


def configure_local():
    template = API_ENV if API_ENV.exists() else ROOT / ".env.development.example"
    settings = read_settings(template)
    if settings.get("DB_HOST") not in {"localhost", "127.0.0.1", "::1"}:
        sys.exit("db-configure is for the local Compose database. Supply separate credentials for a hosted database.")
    runtime = "ironlytic_app"
    if ADMIN_ENV.exists():
        admin = read_settings(ADMIN_ENV)
    else:
        legacy = bool(settings.get("DB_PASSWORD")) and settings.get("DB_USER") != runtime
        if not legacy and settings.get("DB_PASSWORD"):
            sys.exit("An API credential already exists. Supply its separate migration credentials in .env.db-admin.")
        # Existing volumes retain the credential they were initialized with.
        admin = {"POSTGRES_USER": settings["DB_USER"] if legacy else "ironlytic_migrator",
                 "POSTGRES_PASSWORD": settings["DB_PASSWORD"] if legacy else secrets.token_hex(32)}
        write_private(ADMIN_ENV, "".join(key + "=" + shlex.quote(value) + "\n" for key, value in admin.items()))
    if not admin.get("POSTGRES_PASSWORD") or not admin.get("POSTGRES_USER"):
        sys.exit("Missing POSTGRES_USER or POSTGRES_PASSWORD in .env.db-admin.")
    if settings.get("DB_PASSWORD") and settings.get("DB_USER") != admin["POSTGRES_USER"]:
        print("Separate local credentials already configured.")
        return
    if admin["POSTGRES_USER"] == runtime:
        sys.exit("Choose different names for the schema owner and API login.")
    updates = {"DB_USER": runtime, "DB_PASSWORD": secrets.token_hex(32)}
    lines = []
    for line in template.read_text().splitlines():
        key = line.partition("=")[0].strip()
        lines.append(key + "=" + updates.pop(key) if key in updates else line)
    lines.extend(key + "=" + value for key, value in updates.items())
    write_private(API_ENV, "\n".join(lines) + "\n")
    print("Configured separate local migration and API credentials.")


def run(*args, env, **kwargs):
    return subprocess.run(args, env=env, check=True, text=True, **kwargs)


def database_command(action):
    settings = {**read_settings(API_ENV), **os.environ}
    if action == "address":
        print("postgres://{}@{}:{}/{}".format(settings.get("DB_USER", "ironlytic_app"),
              settings.get("DB_HOST", "localhost"), settings.get("DB_PORT", "5433"),
              settings.get("DB_NAME", "ironlytic_development")))
        return
    owner = {**read_settings(ADMIN_ENV), **os.environ}
    user = settings.get("DB_USER", "")
    admin = owner.get("DB_ADMIN_USER") or owner.get("POSTGRES_USER")
    password = owner.get("DB_ADMIN_PASSWORD") or owner.get("POSTGRES_PASSWORD")
    if not admin or not password or not user or user == admin:
        sys.exit("Configure separate database roles first. For local Compose, run make db-configure.")
    env = dict(os.environ, PGUSER=admin, PGPASSWORD=password,
               PGDATABASE=settings.get("DB_NAME", "ironlytic_development"),
               PGHOST=settings.get("DB_HOST", "localhost"), PGPORT=settings.get("DB_PORT", "5433"),
               PGSSLMODE=settings.get("DB_SSLMODE", "disable"), PGCONNECT_TIMEOUT="5")
    psql = ["psql", "-X", "-q", "-w", "-v", "ON_ERROR_STOP=1"]
    schema = settings.get("DB_SCHEMA", "public")
    if action in {"seed", "truncate"}:
        run(*psql, "-f", str(ROOT / "seed" / (action + ".sql")), env=env)
        return
    if action in {"up", "down", "version"}:
        # lib/pq reads credentials from PGUSER/PGPASSWORD; no secret in argv.
        host = env["PGHOST"]
        host = "[" + host + "]" if ":" in host else host
        url = "postgres://" + host + ":" + env["PGPORT"] + "/" + quote(env["PGDATABASE"], safe="") + "?sslmode=" + quote(env["PGSSLMODE"])
        args = ["migrate", "-path", str(ROOT / "migrations"), "-database", url, action]
        if action == "down":
            args.append("1")
        run(*args, env=env)
        return
    if action not in {"provision", "grants"}:
        sys.exit("Unknown database command.")
    if not re.fullmatch(r"[a-z][a-z0-9_]{0,62}", user):
        sys.exit("Use a lowercase PostgreSQL role name for the API.")
    role_exists = run(*psql, "-Atc", "select count(*) from pg_roles where rolname='" + user + "'", env=env, capture_output=True).stdout.strip() == "1"
    if not role_exists:
        if action != "provision":
            sys.exit("Create the API login before applying grants, or use make db-provision locally.")
        secret = settings.get("DB_PASSWORD")
        if not secret or "\n" in secret or "\r" in secret:
            sys.exit("Set a one-line API database password.")
        # psql's password command builds a SCRAM verifier on the client. The raw
        # password never appears in SQL or process arguments. -L/echo is not used.
        # Keep creation and password assignment atomic, including interrupted setup.
        run(*psql, "-1", "-c", "CREATE ROLE " + user + " LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION",
            "-c", "\\password " + user, env=dict(env, PGOPTIONS="-c password_encryption=scram-sha-256"),
            input=secret + "\n" + secret + "\n", start_new_session=True)
    safe_role = run(*psql, "-Atc", "SELECT rolcanlogin AND NOT (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication)"
        " AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid)"
        " AND NOT has_database_privilege(r.rolname,current_database(),'CREATE')"
        " FROM pg_roles r WHERE rolname='" + user + "'", env=env, capture_output=True).stdout.strip()
    if safe_role != "t":
        sys.exit("The API login must be unprivileged and separate from migration ownership.")
    run(*psql, "-v", "schema=" + schema, "-v", "runtime=" + user, "-f", str(GRANTS), env=env)
    if action == "provision":
        runtime_env = dict(env, PGUSER=user, PGPASSWORD=settings.get("DB_PASSWORD", ""))
        run(*psql, "-Atc", "SELECT 1", env=runtime_env, stdout=subprocess.DEVNULL)
    print("Applied API grants.")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("Use configure, up, down, version, provision or grants.")
    try:
        if sys.argv[1] == "configure":
            configure_local()
        else:
            database_command(sys.argv[1])
    except subprocess.CalledProcessError as exc:
        sys.exit(exc.returncode)
