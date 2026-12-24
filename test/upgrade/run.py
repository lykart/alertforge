#!/usr/bin/env python3
"""Run from the checkout with Python 3, Go, Docker and a built bin/alertforge."""

import json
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
PREVIOUS = "c08ad80526e32f92828020a09259707c345f8db954375acae8456cb02a95d54a"
CURRENT = ROOT / "bin/alertforge"
restore = runpy.run_path(str(ROOT / "scripts/restore-test.py"))
run = restore["run"]


def build_previous(root):
    archive = root / "previous.tar"
    run("git", "archive", "-o", archive, PREVIOUS, "backend", cwd=ROOT)
    run("tar", "-xf", archive, cwd=root)
    binary = root / "previous"
    subprocess.run(["go", "build", "-buildvcs=false", "-o", binary, "./cmd/alertforge"],
                   cwd=root / "backend", check=True, timeout=300)
    return binary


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


def verify(directory, mode, pg, version, sid, extra=None):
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
    if version == 8:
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
    verify(clean, mode, pg, 8, clean_id)

    with serve(previous, live, mode, address) as request:
        expected, sid = seed(request)
    revisions = verify(live, mode, pg, 7, sid)
    if mode != "postgres":
        restore["sqlite_copy"](live / "state.db", root / "backup.db")
    if mode != "sqlite":
        with (root / "backup.dump").open("wb") as archive:
            run(*pg, "pg_dump", "-Fc", live.name, stdout=archive)

    with serve(CURRENT, live, mode, address) as request:
        if restore["snapshot"](request) != expected:
            raise RuntimeError("Upgrade changed occurrence, timeline or source")
        extra = silence(request)
    if verify(live, mode, pg, 8, sid, extra) != revisions:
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
    if verify(rollback, mode, pg, 7, sid) != revisions:
        raise RuntimeError("Rollback changed silence snapshots")
    print(f"{mode}: clean v8, upgrade v7 -> v8, backup rollback v7 OK", flush=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        previous = build_previous(root)
        with restore["postgres"]() as (pg, address):
            for mode in ("sqlite", "postgres", "hybrid"):
                exercise(root, previous, mode, pg, address)
