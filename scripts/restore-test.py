#!/usr/bin/env python3
"""Exercise cold restores with synthetic data and a disposable PostgreSQL 17."""

import json
import signal
import socket
import sqlite3
import subprocess
import tempfile
import time
from contextlib import closing, contextmanager
from datetime import datetime, timedelta, timezone
from http.client import HTTPConnection
from pathlib import Path


BINARY = Path(__file__).resolve().parents[1] / "bin/alertforge"


def run(*args, **kwargs):
    return subprocess.run(args, check=True, timeout=60, **kwargs)


@contextmanager
def postgres():
    cid = run("docker", "run", "--rm", "-d", "-p", "127.0.0.1::5432",
              "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "postgres:17-alpine",
              stdout=subprocess.PIPE, text=True).stdout.strip()
    try:
        address = run("docker", "port", cid, "5432/tcp",
                      stdout=subprocess.PIPE, text=True).stdout.strip()
        if not address.startswith("127.0.0.1:"):
            raise RuntimeError("Unexpected PostgreSQL binding")
        pg = ["docker", "exec", "-i", "-u", "postgres", cid]
        for _ in range(60):
            if subprocess.call([*pg, "pg_isready", "-q", "-h", "127.0.0.1"],
                               timeout=5) == 0:
                yield pg, address
                return
            time.sleep(0.5)
        raise TimeoutError("PostgreSQL startup")
    finally:
        run("docker", "rm", "-f", "-v", cid, stdout=subprocess.DEVNULL)


@contextmanager
def serve(directory, mode, address, database):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    sqlite = "{driver: sqlite, path: state.db}"
    pg = "{driver: postgres, dsn_file: dsn}"
    if mode != "sqlite":
        (directory / "dsn").write_text(f"postgres://postgres@{address}/{database}?sslmode=disable")
    config = f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "127.0.0.1:{port}"}}
auth:
  default: {{type: none}}
storage:
  state: {pg if mode == 'postgres' else sqlite}
"""
    if mode == "hybrid":
        config += f"  history: {pg}\n"
    (directory / "alertforge.yaml").write_text(config)
    if mode != "sqlite":
        run(BINARY, "migrate", "--config", "alertforge.yaml", cwd=directory)

    def request(path, alert=None):
        with closing(HTTPConnection("127.0.0.1", port, timeout=5)) as conn:
            if alert:
                conn.request("POST", path, json.dumps([alert]), {"Content-Type": "application/json"})
            else:
                conn.request("GET", path)
            response = conn.getresponse()
            body = response.read()
            if response.status != (204 if alert else 200):
                raise RuntimeError(f"{path}: HTTP {response.status}")
            if path.startswith("/api/v1/"):
                return json.loads(body)

    with subprocess.Popen([BINARY, "serve"], cwd=directory) as app:
        try:
            for _ in range(100):
                if app.poll() is not None:
                    raise RuntimeError("AlertForge exited during startup")
                try:
                    request("/readyz")
                    break
                except ConnectionRefusedError:
                    time.sleep(0.1)
            else:
                raise TimeoutError("AlertForge startup")
            yield request
        finally:
            app.terminate()
            try:
                app.wait(timeout=15)
            except subprocess.TimeoutExpired:
                app.kill()
                raise
        if app.returncode:
            raise RuntimeError("AlertForge did not stop cleanly")


def snapshot(request):
    for _ in range(100):
        sources = request("/api/v1/sources")
        if sources["history"]["pendingBytes"] == 0:
            break
        time.sleep(0.1)
    else:
        raise TimeoutError("History export")
    alerts = request("/api/v1/alerts")["data"]
    if len(alerts) != 1 or len(sources["data"]) != 1:
        raise RuntimeError("Expected one occurrence and one source")
    occurrence = alerts[0]["id"]
    events = request(f"/api/v1/alerts/{occurrence}/timeline")["data"]
    if not occurrence or len(events) != 2:
        raise RuntimeError("Expected an ID and two changes")
    return occurrence, events, sources["data"]


def sqlite_copy(source, target):
    with closing(sqlite3.connect(source.as_uri() + "?mode=ro", uri=True)) as src:
        with closing(sqlite3.connect(target)) as dst:
            src.backup(dst)
            if dst.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
                raise RuntimeError("SQLite integrity check failed")
            if dst.execute("PRAGMA foreign_key_check").fetchall():
                raise RuntimeError("SQLite foreign key violation")


def exercise(root, mode, pg, address):
    original, restored = root / "original", root / "restored"
    original.mkdir()
    restored.mkdir()
    source, target = mode + "_original", mode + "_restored"
    if mode != "sqlite":
        run(*pg, "createdb", source)
    with serve(original, mode, address, source) as request:
        now = datetime.now(timezone.utc) - timedelta(seconds=1)
        alert = {"labels": {"alertname": "RestoreSmoke"},
                 "startsAt": (now - timedelta(minutes=1)).isoformat()}
        request("/api/v2/alerts", alert)
        alert["endsAt"] = now.isoformat()
        request("/api/v2/alerts", alert)
        expected = snapshot(request)

    if mode != "postgres":
        sqlite_copy(original / "state.db", root / "backup.db")
    if mode != "sqlite":
        with (root / "backup.dump").open("wb") as archive:
            run(*pg, "pg_dump", "-Fc", source, stdout=archive)
        run(*pg, "createdb", "-T", "template0", target)
        with (root / "backup.dump").open("rb") as archive:
            run(*pg, "pg_restore", "--single-transaction", "--no-owner",
                "--no-acl", "-d", target, stdin=archive)
    if mode != "postgres":
        sqlite_copy(root / "backup.db", restored / "state.db")
    with serve(restored, mode, address, target) as request:
        if snapshot(request) != expected:
            raise RuntimeError(f"{mode}: restored ID, timeline or source differs")
    print(f"{mode}: restore OK", flush=True)


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    with postgres() as (pg, address):
        for mode in ("sqlite", "postgres", "hybrid"):
            with tempfile.TemporaryDirectory() as tmp:
                exercise(Path(tmp).resolve(), mode, pg, address)
