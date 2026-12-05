#!/usr/bin/env python3
"""Provision a fresh Ironlytic pilot alongside the original staging database."""
import argparse
import base64
import json
import re
import secrets
import shlex
import subprocess
import sys
from urllib.parse import quote, urlsplit


NAMESPACE = "ironlytic-backend-staging"
API_SERVER = "https://10.10.30.33:6443"
DB_HOST = "10.10.30.29"
LEGACY_DB = "ironlytic_staging"
DATABASE = "ironlytic_staging_pilot"
OWNER = DATABASE + "_owner"
RUNTIME = DATABASE + "_app"
PREFIX = "ironlytic-backend-staging-"
CONFIG = PREFIX + "pilot-config"
MIGRATION_SECRET = PREFIX + "pilot-migration"
RUNTIME_SECRET = PREFIX + "pilot-runtime"
ANNOTATION = "ironlytic.com/pilot-database"
DB_MARKER = "ironlytic/staging-pilot/v1"
GATE = "private-access-verified-v1"
SSH = ["ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
       "-o", "ConnectTimeout=5", "postgres"]
KUBE = ["kubectl", "--server", API_SERVER, "--request-timeout=10s",
        "--namespace", NAMESPACE]


def stop(message):
    raise RuntimeError(message)


def invoke(args, step, body=None, private=False):
    try:
        proc = subprocess.run(args, input=body, text=True, capture_output=True, timeout=45)
    except (OSError, subprocess.TimeoutExpired) as exc:
        raise RuntimeError(f"{step} could not run ({type(exc).__name__}).") from None
    if proc.returncode:
        # psql can repeat its input SQL in errors; kubectl may echo a failed Secret.
        detail = "" if private else " " + proc.stderr.strip()[:320]
        stop(f"{step} failed (exit {proc.returncode}).{detail}")
    return proc.stdout


def pg(database, query, *, options=(), body=None, private=False):
    parts = ["sudo", "-n", "-u", "postgres", "psql", "-XAtqw", "-v", "ON_ERROR_STOP=1",
             "-d", database, *options]
    if query is not None:
        parts += ["-c", query]
    return invoke([*SSH, shlex.join(parts)], f"PostgreSQL operation on {database}",
                  body, private=private).strip()


def resource(kind, name, required=False):
    out = invoke([*KUBE, "get", kind, name, "--ignore-not-found", "-o", "json"],
                 f"Read {kind}/{name}", private=(kind == "secret"))
    if not out and required:
        stop(f"Missing {kind}/{name}. Verify the Ironlytic staging cluster.")
    return json.loads(out) if out else None


def create(kind, name, marker, values, *, secret=False):
    manifest = {
        "apiVersion": "v1", "kind": kind,
        "metadata": {"name": name, "namespace": NAMESPACE,
                     "annotations": {ANNOTATION: marker}},
        "stringData" if secret else "data": values,
    }
    if secret:
        manifest.update(type="Opaque", immutable=True)
    invoke([*KUBE, "create", "-f", "-"], f"Create {kind}/{name}",
           json.dumps(manifest), private=secret)


def target_guard():
    ns = resource("namespace", NAMESPACE, required=True)["metadata"]
    uid = ns["uid"]
    if ns.get("name") != NAMESPACE or not re.fullmatch(r"[0-9a-f-]{36}", uid):
        stop("Unexpected staging namespace identity.")
    deployment = resource("deployment", "staging-ironlytic-backend", required=True)
    containers = deployment["spec"]["template"]["spec"]["containers"]
    if not any(c.get("image", "").split(":")[0].split("/")[-2:] ==
               ["tekgeek88", "ironlytic-backend"] for c in containers):
        stop("Unexpected image in staging Ironlytic deployment.")
    old = resource("configmap", PREFIX + "config")
    if old:
        data = old.get("data", {})
        if data.get("DB_NAME") not in (None, "", LEGACY_DB) or data.get("DB_HOST") not in (
                None, "", DB_HOST, "192.168.1.209", "postgres", "postgres.home.arpa"):
            stop("Current staging ConfigMap disagrees with the known database target.")
    addresses = invoke([*SSH, "hostname -I"], "Verify postgres SSH host address")
    if DB_HOST not in addresses.split():
        stop("SSH alias postgres reached an unexpected host.")
    if pg("postgres", f"SELECT EXISTS (SELECT FROM pg_database WHERE datname='{LEGACY_DB}')"
           " AND EXISTS (SELECT FROM pg_available_extensions WHERE name='pgcrypto')"
           " AND current_user='postgres' AND current_setting('port')='5432' AND current_setting('ssl')='on'") != "t":
        stop("Database server did not match the known staging database and prerequisites.")
    return "ironlytic-staging-pilot:" + uid


def visible(kind, name, marker):
    obj = resource(kind, name)
    if obj and (obj["metadata"].get("annotations", {}).get(ANNOTATION) != marker
                or obj["metadata"].get("namespace") != NAMESPACE):
        stop(f"Existing {kind}/{name} is not managed by this staging provisioner.")
    return obj


def database_state():
    return pg("postgres", f"""SELECT json_build_object('owner',pg_get_userbyid(datdba),
             'marker',shobj_description(oid,'pg_database')) FROM pg_database
             WHERE datname='{DATABASE}'""")


def stage_roles(marker):
    # Mark and create each role in one transaction, so retries never adopt an existing login.
    state = {}
    for name in (OWNER, RUNTIME):
        row = pg("postgres", f"""SELECT json_build_object(
            'safe',rolcanlogin AND NOT (rolinherit OR rolsuper OR rolbypassrls OR rolcreatedb
              OR rolcreaterole OR rolreplication OR EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid)),
            'marker',shobj_description(oid,'pg_authid')) FROM pg_roles r WHERE rolname='{name}'""")
        state[name] = bool(row)
        if row and json.loads(row) != {"safe": True, "marker": marker}:
            stop(f"Existing role {name} has conflicting ownership or privileges.")
    return state


def login_secret(obj, name):
    if not obj:
        return None
    try:
        fields = {k: base64.b64decode(v, validate=True).decode()
                  for k, v in obj["data"].items()}
        if name == RUNTIME_SECRET:
            if set(fields) == {"DB_USER","DB_PASSWORD"} and fields["DB_USER"] == RUNTIME:
                return checked_password(fields["DB_PASSWORD"])
        elif set(fields) == {"DATABASE_URL"}:
            url = urlsplit(fields["DATABASE_URL"])
            if (url.scheme, url.hostname, url.port, url.username, url.path, url.query) == (
                "postgresql", DB_HOST, 5432, OWNER, "/" + DATABASE, "sslmode=require"):
                return checked_password(url.password)
    except (KeyError, TypeError, ValueError):
        pass
    stop(f"Unexpected identity or key set in {name}.")


def checked_password(password):
    if not password or not re.fullmatch(r"[A-Za-z0-9_-]{48}", password):
        stop("Existing stage password doesn't match the provisioned format.")
    return password


def prepare(apply, release_bindings):
    marker = target_guard()
    config = {
        "APP_ADDR": ":8080", "ENV": "staging", "DB_HOST": DB_HOST, "DB_PORT": "5432",
        "DB_NAME": DATABASE, "DB_SSLMODE": "require", "IRONLYTIC_PILOT_GATE": GATE,
        "SESSION_COOKIE_NAME": "__Host-ironlytic_session",
        "COOKIE_SECURE": "true", "COOKIE_SAMESITE": "Lax", "CORS_ALLOWED_ORIGINS": "https://staging.ironlytic.com",
    }
    cfg = visible("configmap", CONFIG, marker)
    if cfg and cfg.get("data") != config:
        stop(f"Conflicting data in {CONFIG}.")
    roles = stage_roles(marker)
    db = database_state()
    if db:
        status = json.loads(db)
        if status["owner"] != OWNER or not roles[OWNER] or status["marker"] != DB_MARKER:
            stop(f"Refusing existing {DATABASE} with unverified ownership or marker. Inspect on the staging host.")
    previous = {OWNER: login_secret(visible("secret", MIGRATION_SECRET, marker), MIGRATION_SECRET),
                RUNTIME: login_secret(visible("secret", RUNTIME_SECRET, marker), RUNTIME_SECRET)}
    if any(roles[name] and not previous[name] for name in roles):
        stop("A pilot login exists without its original namespace Secret; refusing to rotate credentials.")
    print(f"Verified {NAMESPACE}, PostgreSQL {DB_HOST}:5432 and legacy database identity.")
    if not apply:
        print(f"Checked fresh sibling target {DATABASE}. Run prepare to provision it.")
        return
    for role in (OWNER, RUNTIME):
        password = previous[role] or secrets.token_urlsafe(36)
        if not previous[role]:
            if role == OWNER:
                dsn = f"postgresql://{OWNER}:{quote(password, safe='')}@{DB_HOST}:5432/{DATABASE}?sslmode=require"
                create("Secret", MIGRATION_SECRET, marker, {"DATABASE_URL": dsn}, secret=True)
            else:
                create("Secret", RUNTIME_SECRET, marker, {"DB_USER": role, "DB_PASSWORD": password}, secret=True)
        if not roles[role]:
            # libpq's \password sends a SCRAM verifier to the server. Raw passwords travel
            # on SSH stdin, never as arguments, environment printed by kubectl, or SQL text.
            pg("postgres", None, options=("-1", "-c", "SET password_encryption='scram-sha-256'",
               "-c", f"CREATE ROLE {role} LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION",
               "-c", f"COMMENT ON ROLE {role} IS '{marker}'", "-c", "\\password " + role),
               body=password+"\n"+password+"\n", private=True)
    if not db:
        pg("postgres", f"CREATE DATABASE {DATABASE} OWNER {OWNER} TEMPLATE template0")
        pg("postgres", f"COMMENT ON DATABASE {DATABASE} IS '{DB_MARKER}'")
    pg("postgres", f"REVOKE ALL ON DATABASE {DATABASE} FROM PUBLIC; GRANT CONNECT ON DATABASE {DATABASE} TO {RUNTIME}")
    pg(DATABASE, f"REVOKE CREATE ON SCHEMA public FROM PUBLIC; GRANT USAGE, CREATE ON SCHEMA public TO {OWNER}")
    if pg(DATABASE, f"SELECT has_database_privilege('{RUNTIME}',current_database(),'CREATE') OR "
          f"has_schema_privilege('{RUNTIME}','public','CREATE')") != "f":
        stop("The runtime login has unexpected CREATE access.")
    if not release_bindings and not cfg:
        print("Database prepared. Gate ConfigMap is absent; the migration job cannot start.")
        print("After verifying both hostnames from trusted and untrusted networks, rerun prepare --private-access-verified.")
        return
    if not cfg:
        create("ConfigMap", CONFIG, marker, config)
    print(f"Prepared {DATABASE} and separate runtime and migration Secrets. Existing deployments and data were preserved.")
    print("Promote the backend staging overlay so its PreSync job applies migrations and grants.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=["check", "prepare"])
    parser.add_argument("--private-access-verified", action="store_true",
                        help="release the gate after completing docs/STAGING-ACCESS.md on both networks")
    args = parser.parse_args()
    try:
        prepare(args.phase == "prepare", args.private_access_verified)
    except RuntimeError as exc:
        sys.exit(str(exc))
