"""Compare real webhook delivery across a two-peer SIGKILL (AM_BIN, task build, Docker)."""

import json
import os
import signal
import socket
import subprocess
import tempfile
import time
from contextlib import ExitStack
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from threading import Thread
from urllib.error import URLError
from urllib.request import Request, urlopen


HOST = "127.0.0.1"
AF = Path(os.environ.get("AF_BIN", Path(__file__).resolve().parents[2] / "bin/alertforge")).resolve()
WINDOW = 6


class Sink(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.events.append((time.monotonic(), body))
        self.send_response(200)
        self.end_headers()


def command(*args, **kwargs):
    return subprocess.check_output(args, timeout=60, text=True, **kwargs).strip()


def wait(check, description):
    deadline = time.monotonic() + 30
    while not check():
        if time.monotonic() >= deadline:
            raise TimeoutError(description)
        time.sleep(0.05)


def postgres(stack, work):
    cid = command("docker", "run", "--rm", "-d", "-p", "127.0.0.1::5432",
                  "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "postgres:17-alpine")
    stack.callback(command, "docker", "rm", "-fv", cid)
    address = command("docker", "port", cid, "5432/tcp")
    if not address.startswith(HOST + ":"):
        raise RuntimeError(address)
    wait(lambda: subprocess.call(["docker", "exec", "-u", "postgres", cid,
                                  "pg_isready", "-qh", HOST], timeout=5) == 0, "PostgreSQL")
    (work / "dsn").write_text(f"postgres://postgres@{address}/postgres?sslmode=disable")


def request(url, batch=None):
    data = json.dumps(batch).encode() if batch else None
    with urlopen(Request(url, data, {"Content-Type": "application/json"}), timeout=3) as r:
        return r.read()


def stop(proc):
    if proc.poll() is None:
        proc.kill()
    proc.wait(timeout=5)


def policies(work, sink):
    (work / "receivers.yaml").write_text(f"""route:
  receiver: synthetic
  group_by: [alertname]
  group_wait: 1s
  group_interval: 4s
  repeat_interval: 1h
receivers:
  - name: synthetic
    webhook_configs:
      - url: http://{HOST}:{sink.server_port}/notify
""")
    (work / "routes.yaml").write_text("""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: synthetic
    target: alert
    match: 'true'
    receiver: synthetic
    group_by: [alertname]
    group_wait: 1s
    group_interval: 4s
    repeat_interval: 1h
""")


def start(stack, work, binary, sink):
    policies(work, sink)
    if binary == AF:
        postgres(stack, work)
    with ExitStack() as ports:
        addresses = []
        for i in range(4 if binary == AM else 2):
            sock = ports.enter_context(socket.socket())
            sock.bind((HOST, 0))
            if i >= 2:
                udp = ports.enter_context(socket.socket(socket.AF_INET, socket.SOCK_DGRAM))
                udp.bind(sock.getsockname())
            addresses.append(f"{HOST}:{sock.getsockname()[1]}")

    peers = {}
    for i, address in enumerate(addresses[:2]):
        url = f"http://{address}"
        if binary == AM:
            gossip = addresses[i + 2]
            args = ["--config.file=receivers.yaml", f"--storage.path=data{i}",
                    f"--web.listen-address={address}", f"--web.external-url={url}",
                    f"--cluster.listen-address={gossip}", f"--cluster.advertise-address={gossip}",
                    "--cluster.peer-timeout=2s", "--cluster.settle-timeout=5s"]
            if i:
                args.append(f"--cluster.peer={addresses[2]}")
        else:
            config = f"peer{i}.yaml"
            (work / config).write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{address}"}}
auth:
  ingest: {{type: none, source_id: synthetic}}
  api: {{type: none}}
storage:
  state: {{driver: postgres, dsn_file: dsn}}
notifications:
  mode: live
  policy_file: routes.yaml
  receivers_file: receivers.yaml
  external_url: {url}
""")
            if not i:
                command(AF, "migrate", "--config", config, cwd=work)
            args = ["serve", "--config", config]
        log = work / f"{i}.log"
        with log.open("wb") as out:
            proc = subprocess.Popen([binary, *args], cwd=work, stdout=out, stderr=out)
        stack.callback(stop, proc)
        peers[url] = proc

        def ready():
            if proc.poll() is not None:
                raise RuntimeError(log.read_text())
            try:
                request(url + ("/-/ready" if binary == AM else "/readyz"))
                return True
            except URLError:
                return False

        wait(ready, f"{binary.name} readiness")
    return peers


def converged(binary, peers):
    if binary == AM:
        clusters = [json.loads(request(url + "/api/v2/status"))["cluster"] for url in peers]
        return all(c["status"] == "ready" and len(c["peers"]) == len(peers) for c in clusters)
    return sum(leader(url) for url in peers) == 1


def leader(url):
    return b"alertforge_worker_leader 1" in request(url + "/metrics").splitlines()


def firing(name):
    now = datetime.now(timezone.utc)
    return {"labels": {"alertname": name}, "startsAt": now.isoformat(),
            "endsAt": (now + timedelta(minutes=10)).isoformat()}


def compare(binary):
    with ExitStack() as stack:
        work = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        sink = stack.enter_context(HTTPServer((HOST, 0), Sink))
        sink.events = []
        thread = Thread(target=sink.serve_forever, daemon=True)
        thread.start()
        stack.callback(thread.join)
        stack.callback(sink.shutdown)
        peers = start(stack, work, binary, sink)
        wait(lambda: converged(binary, peers), "initial convergence")
        urls = list(peers)
        before = firing("Before")
        start_time = time.monotonic()
        for url in peers:
            request(url + "/api/v2/alerts", [before])
        wait(lambda: sink.events, "initial webhook")
        first, body = sink.events[0]
        sender = body["externalURL"].rstrip("/")
        time.sleep(WINDOW)
        if not converged(binary, peers) or (binary == AF and not leader(sender)):
            raise RuntimeError("Unstable cluster or non-leader delivery")
        killed = time.monotonic()
        stop(peers.pop(sender))
        survivor, = peers
        after = firing("After")
        retry = time.monotonic()
        request(survivor + "/api/v2/alerts", [before, after])
        wait(lambda: converged(binary, peers), "single-peer convergence")
        detected = time.monotonic()
        wait(lambda: any(b["alerts"][0]["labels"]["alertname"] == "After"
                         for _, b in sink.events), "takeover webhook")
        time.sleep(WINDOW)
        counts = {"Before": 0, "After": 0}
        print(f"{binary.name}: killed peer {urls.index(sender)} {killed-first:.3f}s after delivery; "
              f"resubmitted +{retry-killed:.3f}s; "
              f"{'one gossip member' if binary == AM else 'new leader'} +{detected-killed:.3f}s")
        for at, body in sink.events:
            alert, = body["alerts"]
            name = alert["labels"]["alertname"]
            source = body["externalURL"].rstrip("/")
            counts[name] += 1
            print(f"  {name} peer={urls.index(source)} "
                  f"POST+{at-(start_time if name == 'Before' else retry):.3f}s "
                  f"kill{at-killed:+.3f}s")
            if body["status"] != "firing" or alert["status"] != "firing" or (
                    name == "After" and source != survivor):
                raise RuntimeError("Unexpected webhook")
        print(f"  counts={counts}, observation window={WINDOW}s after convergence and delivery")
        return counts


if __name__ == "__main__":
    AM = Path(os.environ["AM_BIN"]).resolve() / "alertmanager"
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    version = command(AM, "--version", stderr=subprocess.STDOUT).splitlines()[0]
    if not version.startswith("alertmanager, version 0.35.1 "):
        raise RuntimeError(version)
    print(version)
    results = [compare(binary) for binary in (AM, AF)]
    if results != [{"Before": 1, "After": 1}] * 2:
        raise RuntimeError(f"Unexpected delivery counts: {results}")
