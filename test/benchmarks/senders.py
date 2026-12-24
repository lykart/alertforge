"""Loopback-only synchronized bursts and staggered mixed live notifications."""
import argparse
import collections
import concurrent.futures
import contextlib
import datetime as dt
import http.client
import json
import math
import random
import socket
import sqlite3
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

clock = time.monotonic
host = "127.0.0.1"


def quantiles(values):
    v = sorted(values)
    if not v:
        return {}
    return {key: round(v[math.ceil(len(v)*q)-1]*1000, 2)
            for key, q in [("p50", .5), ("p95", .95), ("max", 1)]}


class Sink(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        data = self.rfile.read(int(self.headers["Content-Length"]))
        at = clock()
        alerts = json.loads(data)["alerts"]
        with self.server.lock:
            for alert in alerts:
                key = (alert["labels"]["instance"], alert["status"])
                self.server.first.setdefault(key, at)
                self.server.copies[key] += 1
            self.server.posts += 1
        self.send_response(200)
        self.end_headers()


def request(conn, path, body=None):
    conn.request("GET" if body is None else "POST", path, body, {"Content-Type": "application/json"})
    response = conn.getresponse()
    return response.status, response.read()


@contextlib.contextmanager
def cluster(binary, af):
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory()))
        with socket.socket() as sock:
            sock.bind((host, 0))
            port = sock.getsockname()[1]
        sink = stack.enter_context(ThreadingHTTPServer((host, 0), Sink))
        sink.lock = threading.Lock()
        sink.first, sink.copies, sink.posts = {}, collections.Counter(), 0
        threading.Thread(target=sink.serve_forever, args=(.05,), daemon=True).start()
        stack.callback(sink.shutdown)
        addr = f"{host}:{port}"
        (root / "receivers.yaml").write_text(f"""route:
  receiver: sink
  group_by: [alertname]
  group_wait: 1s
  group_interval: 2s
  repeat_interval: 1h
receivers:
  - name: sink
    webhook_configs:
      - url: http://{host}:{sink.server_port}/notify
        send_resolved: true
inhibit_rules:
  - source_matchers: ['severity="critical"']
    target_matchers: ['severity="warning"']
    equal: [cluster]
""")
        (root / "routes.yaml").write_text("""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - {name: load, target: alert, match: 'true', receiver: sink, group_by: [alertname],
     group_wait: 1s, group_interval: 2s, repeat_interval: 1h}
""")
        (root / "suppression.yaml").write_text("""apiVersion: alertforge.io/v1alpha1
kind: SuppressionPolicy
inhibit_rules:
  - name: critical-over-warning
    source_matchers: [{name: severity, op: '=', value: critical}]
    target_matchers: [{name: severity, op: '=', value: warning}]
    equal: [cluster]
""")
        (root / "af.yaml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{addr}"}}
auth:
  ingest: {{type: none, source_id: synthetic}}
  api: {{type: none}}
  silences: {{type: none}}
storage:
  state: {{driver: sqlite, path: state.db}}
notifications:
  mode: live
  policy_file: routes.yaml
  receivers_file: receivers.yaml
  suppression_file: suppression.yaml
  min_interval: 10ms
  external_url: http://{addr}
""")
        args = (["serve", "--config", "af.yaml"] if af else
                ["--web.listen-address="+addr, "--cluster.listen-address=",
                 "--config.file=receivers.yaml", "--storage.path=data"])
        proc = stack.enter_context(subprocess.Popen([binary, *args], cwd=root,
                                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
        stack.callback(proc.kill)
        ready = "/readyz" if af else "/-/ready"

        def client():
            conn = http.client.HTTPConnection(host, port, timeout=25)
            stack.callback(conn.close)
            return conn

        admin = client()
        for _ in range(200):
            try:
                if request(admin, ready)[0] == 200:
                    break
            except OSError:
                admin.close()
            if proc.poll() is not None:
                raise RuntimeError(f"startup failed: {binary.name}")
            time.sleep(.05)
        else:
            raise TimeoutError(ready)
        yield admin, client, ready, sink, root


def trace_jobs(root, expected, received):
    planned, delivered = set(), set()
    jobs = []
    with contextlib.closing(sqlite3.connect(f"file:{root}/state.db?mode=ro", uri=True)) as db:
        for state, snapshot in db.execute("SELECT status, snapshot FROM notifications ORDER BY seq"):
            job = json.loads(snapshot)
            items = job["payload"]["alerts"]
            keys = {(item["labels"]["instance"],
                     "resolved" if item.get("endsAt") and not item["endsAt"].startswith("0001-") else "firing")
                    for item in items}
            planned.update(keys)
            if state == "delivered":
                delivered.update(keys)
            jobs.append([items[0]["labels"]["alertname"], job["action"], state, len(keys)])
    missing = expected.keys()-received.keys()
    return dict(jobs=jobs, missing={
        status: dict(not_planned=len(keys-planned), planned_only=len((keys & planned)-delivered),
                     marked_delivered=len(keys & delivered))
        for status in ("firing", "resolved")
        for keys in [{k for k in missing if k[1] == status}]})


def encode(rows):
    return json.dumps(rows, separators=(",", ":")).encode()


def exercise(binary, af, senders, batch, mixed=False, retries=0):
    with cluster(binary, af) as (admin, client, ready, sink, root):
        now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
        start = (now-dt.timedelta(seconds=5)).isoformat()
        end = (now+dt.timedelta(hours=1)).isoformat()

        def item(name, instance, severity="info", deadline=end):
            return dict(labels=dict(alertname=name, instance=instance, severity=severity, cluster="demo"),
                        annotations={"summary": "Synthetic load"}, startsAt=start, endsAt=deadline)

        if mixed:
            silence = dict(matchers=[dict(name="alertname", value="Muted", isRegex=False, isEqual=True)],
                           startsAt=start, endsAt=end, createdBy="benchmark", comment="synthetic")
            if request(admin, "/api/v2/silences", encode(silence))[0] not in (200, 201):
                raise RuntimeError("silence rejected")
            controls = [item("Root", "root", "critical"), item("Child", "child", "warning"),
                        item("Muted", "muted")]
            if request(admin, "/api/v2/alerts", encode(controls))[0] not in (200, 204):
                raise RuntimeError("controls rejected")
        conns = [client() for _ in range(senders)]
        for c in conns:
            if request(c, ready)[0] != 200:
                raise RuntimeError("connection warmup failed")
        expected, active, attempts, elapsed = {}, {}, [], []

        def rows(i, wave):
            if not mixed:
                return [item(f"Outage{i//10}", f"{i}-{j}") for j in range(batch)]
            current = [item(f"Wave{wave}", f"w{wave}-{i}-{j}") for j in range(2)]
            deadline = (now+dt.timedelta(hours=1, seconds=wave*5)).isoformat()
            current += [item("Steady", f"s{i}-{j}", deadline=deadline) for j in range(6)]
            if wave:
                closed = dt.datetime.now(dt.timezone.utc).isoformat()
                current += [item(f"Wave{wave-1}", f"w{wave-1}-{i}-{j}", deadline=closed) for j in range(2)]
            return current

        with concurrent.futures.ThreadPoolExecutor(senders) as pool:
            for wave in range(7 if mixed else 1):
                groups = [rows(i, wave) for i in range(senders)]
                bodies = list(map(encode, groups))
                barrier = threading.Barrier(senders+1, timeout=15)

                def submit(i):
                    barrier.wait()
                    if mixed:
                        time.sleep(i*5/senders)
                    begin = clock()
                    statuses = []
                    rng = random.Random(i)
                    for n in range(retries+1):
                        try:
                            status, _ = request(conns[i], "/api/v2/alerts", bodies[i])
                        except (OSError, http.client.HTTPException):
                            conns[i].close()
                            status = 0
                        statuses.append(status)
                        if status != 503 or n == retries:
                            break
                        time.sleep(rng.uniform(.5, 1.5)*min(2, .1*2**n))
                    return begin, clock(), statuses

                futures = [pool.submit(submit, i) for i in range(senders)]
                barrier.wait()
                replies = [f.result() for f in futures]
                elapsed.append(round(max(r[1] for r in replies)-min(r[0] for r in replies), 3))
                for group, (begin, finish, statuses) in zip(groups, replies):
                    attempts.append((wave, statuses, round((finish-begin)*1000, 2)))
                    if statuses[-1] not in (200, 204):
                        continue
                    for row in group:
                        instance = row["labels"]["instance"]
                        if mixed and instance.startswith(f"w{wave-1}-"):
                            active.pop(instance, None)
                            expected[instance, "resolved"] = begin
                        else:
                            active[instance] = row["endsAt"]
                            expected.setdefault((instance, "firing"), begin)

        deadline = clock()+12
        while clock() < deadline:
            with sink.lock:
                if expected.keys() <= sink.first.keys():
                    break
            time.sleep(.1)
        code, raw = request(admin, "/api/v2/alerts")
        if code != 200:
            raise RuntimeError(("read alerts", code))
        actual = {r["labels"]["instance"]: r for r in json.loads(raw)}
        controls = {}
        if mixed:
            controls = dict(silenced=bool(actual["muted"]["status"]["silencedBy"]),
                            inhibited=bool(actual["child"]["status"]["inhibitedBy"]))
            for name in ("muted", "child", "root"):
                actual.pop(name)
        mismatch = sum(dt.datetime.fromisoformat(actual[k]["endsAt"].replace("Z", "+00:00"))
                       != dt.datetime.fromisoformat(active[k]) for k in active.keys() & actual.keys())
        with sink.lock:
            received = sink.first.copy()
            posts = sink.posts
            copies = sum(sink.copies.values())
        if mixed:
            controls.update(root_sent=("root", "firing") in received,
                            child_sent=("child", "firing") in received, muted_sent=("muted", "firing") in received)
        delivery = {}
        for status in ("firing", "resolved"):
            keys = {k for k in expected if k[1] == status}
            delivery[status] = dict(expected=len(keys), missing=len(keys-received.keys()),
                                    ms=quantiles([received[k]-expected[k] for k in keys & received.keys()]))
        return dict(server="af" if af else "am", senders=senders, batch=batch, mixed=mixed, retries=retries,
                    initial_http=dict(collections.Counter(s[0] for _, s, _ in attempts)),
                    final_http=dict(collections.Counter(s[-1] for _, s, _ in attempts)),
                    accepted_ms=quantiles([ms/1000 for _, s, ms in attempts if s[-1] in (200, 204)]),
                    wave_seconds=elapsed, active=len(actual), state_diff=len(active.keys() ^ actual.keys()),
                    deadline_diff=mismatch, controls=controls, delivery=delivery, webhook_posts=posts,
                    webhook_items=copies, unexpected=len(received.keys()-expected.keys()-{("root", "firing")}),
                    attempts=attempts, trace=trace_jobs(root, expected, received) if af and mixed else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("am", type=Path)
    parser.add_argument("af", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--scenario", choices=["burst", "mixed", "retry"], required=True)
    args = parser.parse_args()
    cases = [(n, b) for n in (10, 50, 100) for b in (1, 10, 100, 1000)]
    if args.scenario == "mixed":
        cases = [(100, 10)]
    if args.scenario == "retry":
        cases = [(100, 10), (100, 100)]
    runs = []
    args.output.parent.mkdir(exist_ok=True, parents=True)
    for senders, batch in cases:
        for af in (True, False):
            if not af and args.scenario == "retry":
                continue
            result = exercise((args.af if af else args.am).resolve(), af, senders, batch,
                              args.scenario == "mixed", 6 if args.scenario == "retry" else 0)
            runs.append(result)
            args.output.write_text(json.dumps(runs, separators=(",", ":"))+"\n")
            print(result["server"], senders, batch, result["final_http"], result["accepted_ms"],
                  result["delivery"], result["controls"], flush=True)
