#!/usr/bin/env python3
"""Exercise the initial schema, preview compatibility and backup rollback."""

import json
import os
import re
import runpy
import socket
import sqlite3
import subprocess
import tempfile
import time
from contextlib import closing, contextmanager
from datetime import datetime, timedelta, timezone
from http.client import HTTPConnection
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
CURRENT = ROOT / "bin/alertforge"
restore = runpy.run_path(str(ROOT / "scripts/restore-test.py"))
run = restore["run"]


def compare_schema(clean, live, mode, pg):
    def sqlite(directory):
        with closing(sqlite3.connect((directory / "state.db").as_uri() + "?mode=ro", uri=True)) as db:
            return [(name, re.sub(r"\s+", "", sql)) for name, sql in db.execute(
                "SELECT name, sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY name")]

    def postgres(directory):
        ddl = run(*pg, "pg_dump", "--schema-only", "--no-owner", "--no-acl", directory.name,
                  stdout=subprocess.PIPE, text=True).stdout
        return [line for line in ddl.splitlines() if not line.startswith(("\\restrict ", "\\unrestrict "))]

    if mode != "postgres" and sqlite(clean) != sqlite(live):
        raise RuntimeError("SQLite schemas differ")
    if mode != "sqlite" and postgres(clean) != postgres(live):
        raise RuntimeError("PostgreSQL schemas differ")


@contextmanager
def serve(binary, directory, mode, address):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    pg = "{driver: postgres, dsn_file: dsn}"
    if mode != "sqlite":
        (directory / "dsn").write_text(f"postgres://postgres@{address}/{directory.name}?sslmode=disable")
    state = pg if mode == "postgres" else "{driver: sqlite, path: state.db}"
    config = f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "127.0.0.1:{port}"}}
auth:
  default: {{type: none}}
  silences: {{type: none}}
storage:
  state: {state}
"""
    if mode == "hybrid":
        config += f"  history: {pg}\n"
    (directory / "alertforge.yaml").write_text(config)
    run(binary, "migrate", cwd=directory)

    def request(path, payload=None):
        with closing(HTTPConnection("127.0.0.1", port, timeout=5)) as conn:
            if payload is None:
                conn.request("GET", path)
            else:
                conn.request("POST", path, json.dumps(payload),
                             {"Content-Type": "application/json", "X-AlertForge-Write": "1"})
            response = conn.getresponse()
            body = response.read()
            if response.status not in (200, 201, 204):
                raise RuntimeError(f"{path}: HTTP {response.status}: {body!r}")
            if path.startswith("/api/v1/"):
                return json.loads(body)

    with subprocess.Popen([binary, "serve"], cwd=directory) as app:
        try:
            for _ in range(100):
                if app.poll() is not None:
                    raise RuntimeError("Server exited during startup")
                try:
                    request("/readyz")
                    break
                except ConnectionRefusedError:
                    time.sleep(0.1)
            else:
                raise TimeoutError("Server startup")
            yield request
        finally:
            app.terminate()
            try:
                app.wait(timeout=15)
            except subprocess.TimeoutExpired:
                app.kill()
                raise
        if app.returncode:
            raise RuntimeError("Unclean shutdown")


def silence(request):
    now = datetime.now(timezone.utc)
    return request("/api/v1/silences", {
        "matchers": [{"name": "alertname", "op": "=", "value": "UpgradeSmoke"}],
        "startsAt": (now - timedelta(minutes=1)).isoformat(),
        "endsAt": (now + timedelta(hours=1)).isoformat(), "comment": "upgrade rehearsal",
    })["id"]


def seed(request):
    sid = silence(request)
    request(f"/api/v1/silences/{sid}/expire", {"revision": 1})
    now = datetime.now(timezone.utc) - timedelta(seconds=1)
    alert = {"labels": {"alertname": "UpgradeSmoke"},
             "startsAt": (now - timedelta(minutes=1)).isoformat()}
    request("/api/v2/alerts", [alert])
    alert["endsAt"] = now.isoformat()
    request("/api/v2/alerts", [alert])
    return restore["snapshot"](request), sid


def verify(directory, mode, pg, sid, extra=None, version=1):
    def query(sql):
        if mode == "postgres":
            result = run(*pg, "psql", "-XAt", "-F", "\t", "-d", directory.name, "-c", sql,
                         stdout=subprocess.PIPE, text=True)
            return [tuple(line.split("\t")) for line in result.stdout.splitlines()]
        with closing(sqlite3.connect((directory / "state.db").as_uri() + "?mode=ro", uri=True)) as db:
            return [tuple(map(str, row)) for row in db.execute(sql)]

    schema = "SELECT schema_version FROM storage_meta"
    if query(schema) != [(str(version),)]:
        raise RuntimeError(f"Expected state schema v{version}")
    if mode == "hybrid":
        result = run(*pg, "psql", "-XAt", "-d", directory.name, "-c", schema,
                     stdout=subprocess.PIPE, text=True)
        if result.stdout.strip() != str(version):
            raise RuntimeError(f"Expected history schema v{version}")
    rows = query("SELECT id, revision, snapshot FROM silence_revisions ORDER BY id, revision")
    expected = [(sid, "1"), (sid, "2")]
    if extra:
        expected.append((extra, "1"))
    if [row[:2] for row in rows] != sorted(expected):
        raise RuntimeError("Unexpected silence revisions")
    audit = query("SELECT resource, revision, action, actor FROM admin_audit ORDER BY seq")
    actors = {(key, rev): json.loads(data)["actor"] for key, rev, data in rows}
    if audit != [(key, rev, "silence.create" if rev == "1" else "silence.expire", actors[key, rev])
                 for key, rev in expected]:
        raise RuntimeError("Audit differs from silence history")
    return [row for row in rows if row[0] == sid]


def exercise(root, previous, mode, pg, address):
    clean, live, rollback = [root / f"{mode}_{name}" for name in ("clean", "live", "rollback")]
    for directory in (clean, live, rollback):
        directory.mkdir()
        if mode != "sqlite":
            run(*pg, "createdb", directory.name)
    with serve(CURRENT, clean, mode, address) as request:
        _, clean_id = seed(request)
    verify(clean, mode, pg, clean_id)

    with serve(previous, live, mode, address) as request:
        expected, sid = seed(request)
    compare_schema(clean, live, mode, pg)
    version = 8 if previous != CURRENT else 1
    revisions = verify(live, mode, pg, sid, version=version)
    if mode != "postgres":
        restore["sqlite_copy"](live / "state.db", root / "backup.db")
    if mode != "sqlite":
        with (root / "backup.dump").open("wb") as archive:
            run(*pg, "pg_dump", "-Fc", live.name, stdout=archive)

    if version == 8:
        sql = (ROOT / "scripts/preview-v8.sql").read_text()
        if mode != "postgres":
            with closing(sqlite3.connect(live / "state.db")) as db:
                db.executescript(sql)
        if mode != "sqlite":
            run(*pg, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-d", live.name, input=sql, text=True)
    with serve(CURRENT, live, mode, address) as request:
        if restore["snapshot"](request) != expected:
            raise RuntimeError("Upgrade changed occurrence, timeline or source")
        extra = silence(request)
    if verify(live, mode, pg, sid, extra) != revisions:
        raise RuntimeError("Upgrade changed silence snapshots")

    if mode != "postgres":
        restore["sqlite_copy"](root / "backup.db", rollback / "state.db")
    if mode != "sqlite":
        with (root / "backup.dump").open("rb") as archive:
            run(*pg, "pg_restore", "--single-transaction", "--no-owner", "--no-acl",
                "-d", rollback.name, stdin=archive)
    with serve(previous, rollback, mode, address) as request:
        if restore["snapshot"](request) != expected:
            raise RuntimeError("Rollback changed occurrence, timeline or source")
    if verify(rollback, mode, pg, sid, version=version) != revisions:
        raise RuntimeError("Rollback changed silence snapshots")
    trial = "preview upgrade" if previous != CURRENT else "idempotent migration"
    print(f"{mode}: clean v1, {trial}, backup rollback OK", flush=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        previous = Path(os.environ.get("ALERTFORGE_PREVIOUS_BIN", CURRENT)).resolve()
        with restore["postgres"]() as (pg, address):
            for mode in ("sqlite", "postgres", "hybrid"):
                exercise(root, previous, mode, pg, address)
