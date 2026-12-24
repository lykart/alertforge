"""Time a synthetic multi-cluster outage and recovery through live webhooks."""
import argparse
import datetime as dt
import http.client
import json
import platform
import queue
import socket
import subprocess
import tempfile
import threading
import time
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from textwrap import indent


HOST = "127.0.0.1"
BATCH = 1000
LIMIT = 150
ROUTE = """receiver: synthetic
group_by: [alertname, cluster]
group_wait: 2s
group_interval: 5s
repeat_interval: 1h"""


class Sink(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        raw = self.rfile.read(int(self.headers["Content-Length"]))
        self.server.events.put((time.monotonic(), raw))
        self.send_response(200)
        self.end_headers()


def configure(root, name, addr, port, fast):
    (root / "data").mkdir()
    (root / "receivers.yml").write_text(f"""route:
{indent(ROUTE, '  ')}
receivers:
  - name: synthetic
    webhook_configs:
      - url: http://{HOST}:{port}/notify
        send_resolved: true
""")
    if name == "am":
        return ["--config.file=receivers.yml", "--storage.path=data",
                "--web.listen-address=" + addr, "--cluster.listen-address="], "/-/ready"
    (root / "policy.yml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: synthetic
    target: alert
    match: 'true'
{indent(ROUTE, '    ')}
""")
    (root / "af.yml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{addr}"}}
auth:
  default: {{type: none}}
storage:
  state: {{driver: sqlite, path: data/state.db}}
notifications:
  mode: live
  policy_file: policy.yml
  receivers_file: receivers.yml
  external_url: http://{addr}
""" + ("  min_interval: 10ms\n" if fast else ""))
    return ["serve", "--config", "af.yml"], "/readyz"


def labels(i):
    return dict(alertname="TargetDown", cluster=f"cluster-{i // BATCH}",
                instance=f"node-{i}:9100", severity="critical")


def phase(row, conn, events, proc, status, end):
    size = row["size"]
    metrics = row[status] = dict(endsAt=end, http=Counter(), webhooks=0,
                                 unique=0, duplicates=0, invalid=0, groups=0)
    batches = [json.dumps([
        dict(labels=labels(i), annotations={"summary": "Exporter unreachable"},
             startsAt=row["startsAt"], endsAt=end)
        for i in range(base, base+BATCH)]).encode() for base in range(0, size, BATCH)]
    seen = set()
    groups = set()
    latencies = []
    start = time.monotonic()
    for batch in batches:
        before = time.monotonic()
        if before-start >= LIMIT:
            raise TimeoutError("ingest")
        conn.request("POST", "/api/v2/alerts", batch, {"Content-Type": "application/json"})
        response = conn.getresponse()
        response.read()
        metrics["http"][response.status] += 1
        latencies.append(time.monotonic()-before)
    metrics.update(post_s=time.monotonic()-start, max_batch_s=max(latencies))
    if set(metrics["http"]) != {200 if row["profile"] == "am" else 204}:
        row["errors"].append(status + ": unexpected HTTP status")
    deadline = start+LIMIT
    while len(seen) < size:
        if time.monotonic() >= deadline or proc.poll() is not None:
            break
        try:
            received, raw = events.get(timeout=.25)
        except queue.Empty:
            continue
        body = json.loads(raw)
        metrics["webhooks"] += 1
        metrics.setdefault("first_s", received-start)
        metrics["last_s"] = received-start
        for alert in body["alerts"]:
            item = alert["labels"]
            i = int(item["instance"].split(":")[0].removeprefix("node-"))
            expected = labels(i)
            if row["profile"] == "af":
                expected["alertforge_source"] = "anonymous"
            if (not 0 <= i < size or item != expected or alert["status"] != status
                    or body["groupLabels"]["cluster"] != item["cluster"]):
                metrics["invalid"] += 1
                continue
            if i in seen:
                metrics["duplicates"] += 1
            seen.add(i)
            groups.add(item["cluster"])
    metrics.update(unique=len(seen), missing=size-len(seen), groups=len(groups))
    if len(seen) != size or metrics["invalid"]:
        row["errors"].append(status + ": incomplete or invalid webhook coverage")
    print(row["profile"], size, status, metrics, flush=True)


def exercise(row, binary, root, sink):
    with socket.socket() as sock:
        sock.bind((HOST, 0))
        addr = f"{HOST}:{sock.getsockname()[1]}"
    args, ready = configure(root, row["profile"], addr, sink.server_port, row.get("fast", False))
    conn = http.client.HTTPConnection(addr, timeout=15)
    proc = subprocess.Popen([binary, *args], cwd=root, stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL)
    try:
        for _ in range(100):
            if proc.poll() is not None:
                raise RuntimeError(f"server exited: {proc.returncode}")
            try:
                conn.request("GET", ready)
                response = conn.getresponse()
                response.read()
                if response.status == 200:
                    break
            except OSError:
                conn.close()
            time.sleep(.05)
        else:
            raise TimeoutError(ready)
        now = dt.datetime.now(dt.timezone.utc)
        row["startsAt"] = (now-dt.timedelta(seconds=1)).isoformat(timespec="milliseconds")
        phase(row, conn, sink.events, proc, "firing",
              (now+dt.timedelta(hours=1)).isoformat(timespec="milliseconds"))
        if not row["firing"]["missing"]:
            phase(row, conn, sink.events, proc, "resolved",
                  dt.datetime.now(dt.timezone.utc).isoformat(timespec="milliseconds"))
    finally:
        conn.close()
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("am", type=Path)
    parser.add_argument("af", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--fast", action="store_true", help="AlertForge only, 10 ms receiver interval")
    args = parser.parse_args()
    args.output.parent.mkdir(exist_ok=True, parents=True)
    binaries = {"am": args.am.resolve(), "af": args.af.resolve()}
    results = dict(system=platform.system(), arch=platform.machine(), batch=BATCH,
                   route=ROUTE.splitlines(), versions={}, runs=[])
    for name, binary in binaries.items():
        results["versions"][name] = subprocess.check_output(
            [binary, "--version" if name == "am" else "version"],
            stderr=subprocess.STDOUT, text=True, timeout=5).splitlines()[0]
    for size in (10000, 50000):
        for name, binary in binaries.items():
            if args.fast and name == "am":
                continue
            row = dict(profile=name, size=size, errors=[], fast=args.fast)
            results["runs"].append(row)
            with tempfile.TemporaryDirectory() as tmp, ThreadingHTTPServer((HOST, 0), Sink) as sink:
                sink.events = queue.Queue()
                threading.Thread(target=sink.serve_forever, daemon=True).start()
                try:
                    exercise(row, binary, Path(tmp), sink)
                except Exception as exc:
                    row["errors"].append(repr(exc))
                    print(name, size, row["errors"], flush=True)
                finally:
                    sink.shutdown()
            args.output.write_text(json.dumps(results, indent=2) + "\n")
    raise SystemExit(int(any(row["errors"] for row in results["runs"])))
