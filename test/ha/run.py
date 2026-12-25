"""Exercise three local AlertForge processes against one disposable PostgreSQL."""

import hashlib
import json
import signal
import socket
import subprocess
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, closing
from datetime import datetime, timedelta, timezone
from http.client import HTTPConnection, RemoteDisconnected
from pathlib import Path
from threading import Barrier


BINARY = Path(__file__).resolve().parents[2] / "bin/alertforge"
HOST = "127.0.0.1"
ALERTS = "/api/v1/alerts"


def command(*args, **kwargs):
    return subprocess.check_output(args, timeout=60, text=True, **kwargs).strip()


def wait(check, interval=0.1):
    deadline = time.monotonic() + 30
    while not check():
        if time.monotonic() >= deadline:
            raise TimeoutError(check.__name__)
        time.sleep(interval)


def request(port, path, batch=None):
    with closing(HTTPConnection(HOST, port, timeout=15)) as conn:
        if batch:
            conn.request("POST", path, json.dumps(batch), {"Content-Type": "application/json"})
        else:
            conn.request("GET", path)
        response = conn.getresponse()
        body = response.read()
        if response.status != (204 if batch else 200):
            raise RuntimeError(f"{path}: HTTP {response.status}: {body[:200]}")
        if path.startswith(ALERTS):
            return json.loads(body)["data"]
        return body.decode()


def leader(ports):
    flags = []
    for port in ports:
        samples = [line.split()[1] for line in request(port, "/metrics").splitlines()
                   if line.startswith("alertforge_worker_leader ")]
        assert samples in (["0"], ["1"]), samples
        flags.append(int(samples[0]))
    assert sum(flags) <= 1, flags
    if any(flags):
        return ports[flags.index(1)]


def post(port, batch):
    start = time.monotonic()
    request(port, "/api/v2/alerts", batch)
    return (time.monotonic() - start) * 1000


def stop(server):
    if server.poll() is None:
        server.terminate()
        try:
            server.wait(timeout=12)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()


def serve(stack, directory, port):
    log = directory / f"{port}.log"
    with log.open("wb") as out:
        server = subprocess.Popen([BINARY, "serve", "--config", f"{port}.yaml"],
                                  cwd=directory, stdout=out, stderr=out)
    stack.callback(stop, server)

    def ready():
        if server.poll() is not None:
            raise RuntimeError(log.read_text())
        if b'"msg":"listening"' not in log.read_bytes():
            return False
        request(port, "/readyz")
        return True

    wait(ready, interval=0.005)
    return server


def load(ports, shared, phase):
    workers = ports * (6 // len(ports))
    barrier = Barrier(len(workers))

    def send(index):
        barrier.wait(timeout=5)
        samples = []
        for i in range(50):
            labels = {"alertname": "Load", "instance": f"{phase}-{index}-{i}"}
            samples.append(post(workers[index], [shared, {"labels": labels}]))
        return samples

    start = time.monotonic()
    with ThreadPoolExecutor(len(workers)) as pool:
        samples = sorted(t for group in pool.map(send, range(len(workers))) for t in group)
    elapsed = time.monotonic() - start
    n = len(samples)
    print(f"{phase}: {n} POSTs in {elapsed:.3f}s, {n / elapsed:.1f} req/s, "
          f"p50 {samples[n // 2 - 1]:.1f} ms, p95 {samples[n * 95 // 100 - 1]:.1f} ms")
    return n


def interrupt(pg, server, ports, batch):
    with subprocess.Popen([*pg, "psql", "-XqAt", "-v", "ON_ERROR_STOP=1"],
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as lock:
        lock.stdin.write("BEGIN; LOCK alert_state IN SHARE MODE; SELECT 1;\n")
        lock.stdin.flush()
        assert lock.stdout.readline().strip() == "1"
        with ThreadPoolExecutor(1) as pool:
            pending = pool.submit(post, ports[0], batch)
            try:
                def blocked():
                    if pending.done():
                        pending.result()
                        raise RuntimeError("Write unexpectedly completed")
                    return command(*pg, "psql", "-XAtc", """
                        SELECT count(*) FROM pg_locks
                        WHERE relation='alert_state'::regclass AND NOT granted
                        AND mode IN ('RowExclusiveLock','RowShareLock')
                    """) == "1"

                wait(blocked)
                assert leader(ports) == ports[0]
                killed = time.monotonic()
                server.kill()
                assert server.wait(timeout=5) == -signal.SIGKILL
                try:
                    pending.result(timeout=5)
                except (RemoteDisconnected, ConnectionResetError):
                    pass
                else:
                    raise RuntimeError("Expected interrupted HTTP connection")
            finally:
                lock.communicate("ROLLBACK;\n", timeout=5)
    print(f"Survivor retry: {post(ports[1], batch):.1f} ms")
    return killed


def database_outage(cid, ports):
    batch = [{"labels": {"alertname": "DatabaseOutage"},
              "startsAt": datetime.now(timezone.utc).isoformat()}]

    def unavailable(port):
        request(port, "/healthz")
        for path, body in (("/readyz", None), ("/api/v2/alerts", json.dumps(batch))):
            with closing(HTTPConnection(HOST, port, timeout=15)) as conn:
                conn.request("GET" if body is None else "POST", path, body,
                             {"Content-Type": "application/json"})
                response = conn.getresponse()
                assert response.status == 503, (path, response.status)

    command("docker", "pause", cid)
    try:
        with ThreadPoolExecutor(len(ports)) as pool:
            list(pool.map(unavailable, ports))
    finally:
        command("docker", "unpause", cid)
    wait(lambda: leader(ports))
    path = f"{ALERTS}?label=alertname%3DDatabaseOutage"
    for port in ports:
        request(port, "/readyz")
        assert not request(port, path)
    post(ports[0], batch)
    rows = [request(port, path) for port in ports]
    assert all(len(page) == 1 for page in rows)
    assert len({page[0]["id"] for page in rows}) == 1
    print("PASS database stall: live, not ready, writes rejected, single retry committed")


def exercise(stack, directory, ports, pg):
    start = time.monotonic()
    with ThreadPoolExecutor(len(ports)) as pool:
        starts = {port: pool.submit(serve, stack.enter_context(ExitStack()), directory, port) for port in ports}
        servers = {port: future.result() for port, future in starts.items()}
    print(f"Empty database to three ready replicas (parallel): {(time.monotonic() - start) * 1000:.1f} ms")
    assert command(*pg, "psql", "-XAtc", "SELECT count(*) FROM goose_db_version WHERE version_id > 0") == "1"
    wait(lambda: leader(ports))
    now = datetime.now(timezone.utc)
    shared = {"labels": {"alertname": "Shared"}, "startsAt": (now - timedelta(minutes=1)).isoformat()}
    count = load(ports, shared, "healthy")
    original = leader(ports)
    assert original is not None
    ports = [original] + [port for port in ports if port != original]
    print("Before kill: A=1 B=0 C=0")

    def occurrence(port, name):
        rows = request(port, f"{ALERTS}?label=alertname%3D{name}")
        assert len(rows) == 1, rows
        return rows[0]

    shared_id = occurrence(ports[0], "Shared")["id"]
    deadline = (datetime.now(timezone.utc) + timedelta(seconds=6)).replace(microsecond=0)
    lease = dict(shared, labels={"alertname": "Lease"}, endsAt=deadline.isoformat())
    post(ports[0], [lease])
    lease_id = occurrence(ports[0], "Lease")["id"]
    retry = [{"labels": {"alertname": "Interrupted"}, "startsAt": now.isoformat()}]
    killed = interrupt(pg, servers[original], ports, retry)
    wait(lambda: leader(ports[1:]))
    replacement = leader(ports[1:])
    assert replacement is not None
    print(f"Replacement: {'ABC'[ports.index(replacement)]} after "
          f"{(time.monotonic() - killed) * 1000:.1f} ms")
    retry_id = occurrence(ports[2], "Interrupted")["id"]
    assert datetime.now(timezone.utc) < deadline
    assert occurrence(ports[2], "Lease")["status"] == "firing"
    count += load(ports[1:], shared, "degraded")
    wait(lambda: occurrence(ports[2], "Lease")["status"] == "expired")
    assert leader(ports[1:]) == replacement
    expired = occurrence(ports[1], "Lease")
    assert datetime.fromisoformat(expired["endsAt"].replace("Z", "+00:00")) == deadline
    post(ports[2], [dict(shared, endsAt=datetime.now(timezone.utc).isoformat())])
    start = time.monotonic()
    serve(stack, directory, ports[0])
    print(f"Restart to ready: {(time.monotonic() - start) * 1000:.1f} ms")
    assert leader(ports) == replacement
    post(ports[0], [shared, *retry])
    for port in ports:
        for name, identity, status, changes in (
            ("Shared", shared_id, "resolved", ["opened", "closed"]),
            ("Interrupted", retry_id, "firing", ["opened"]),
            ("Lease", lease_id, "expired", ["opened", "expired"]),
        ):
            row = occurrence(port, name)
            assert (row["id"], row["status"]) == (identity, status), row
            events = request(port, f"{ALERTS}/{identity}/timeline")
            assert [event["kind"] for event in events] == changes, events
    totals = command(*pg, "psql", "-XAtc", """
        SELECT (SELECT count(*) FROM alert_state), (SELECT count(*) FROM alert_occurrences),
               count(*), count(DISTINCT occurrence_id) FILTER (WHERE kind='opened')
        FROM alert_changes
    """)
    assert totals == f"{count+3}|{count+3}|{count+5}|{count+3}", totals
    assert leader(ports) == replacement
    print("After restart: sole leader", "ABC"[ports.index(replacement)])
    print("PASS state|occurrences|changes|distinct openings:", totals)


def main():
    if not __debug__:
        raise RuntimeError("Run with assertions enabled")
    digest = hashlib.sha256(BINARY.read_bytes()).hexdigest()
    print("Binary SHA-256:", digest)
    with ExitStack() as stack:
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        cid = command("docker", "run", "--rm", "-d", "-p", "127.0.0.1::5432",
                      "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "postgres:17-alpine")
        stack.callback(command, "docker", "rm", "-fv", cid)
        address = command("docker", "port", cid, "5432/tcp")
        assert address.startswith(HOST + ":")
        pg = ["docker", "exec", "-i", "-u", "postgres", cid]
        wait(lambda: subprocess.call([*pg, "pg_isready", "-qh", HOST], timeout=5) == 0)
        command(*pg, "psql", "-Xv", "ON_ERROR_STOP=1", "-c",
                "CREATE ROLE alertforge LOGIN; GRANT CREATE ON SCHEMA public TO alertforge")
        (directory / "dsn").write_text(f"postgres://alertforge@{address}/postgres?sslmode=disable")
        with ExitStack() as sockets:
            ports = []
            for _ in range(3):
                sock = sockets.enter_context(socket.socket())
                sock.bind((HOST, 0))
                port = sock.getsockname()[1]
                ports.append(port)
                (directory / f"{port}.yaml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{HOST}:{port}"}}
auth:
  ingest: {{type: none, source_id: synthetic}}
  api: {{type: none}}
storage:
  state: {{driver: postgres, dsn_file: dsn}}
""")
        exercise(stack, directory, ports, pg)
        database_outage(cid, ports)
        assert hashlib.sha256(BINARY.read_bytes()).hexdigest() == digest


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    main()
