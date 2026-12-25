"""Measure SQLite journal growth and compare CEL drafts over the recorded window."""
import argparse
import datetime as dt
import json
import platform
import socket
import sqlite3
import statistics
import subprocess
import tempfile
import time
import urllib.parse
import urllib.request
from pathlib import Path


def configure(root, addr, profile):
    if profile == "am":
        (root / "am.yml").write_text(
            "route: {receiver: sink, group_by: [alertname], group_wait: 30s}\n"
            "receivers: [{name: sink}]\n")
        return ["--config.file=am.yml", "--storage.path=data",
                "--web.listen-address=" + addr, "--cluster.listen-address="], "/-/ready"
    (root / "policy.yml").write_text("""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: sink
    target: alert
    match: 'true'
    receiver: sink
    group_by: [alertname]
    group_wait: 30s
""")
    (root / "af.yml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{addr}"}}
auth:
  default: {{type: none}}
storage:
  state: {{driver: sqlite, path: data/state.db}}
""" + ("notifications: {mode: shadow, policy_file: policy.yml}\n" if profile == "shadow" else ""))
    return ["serve", "--config", "af.yml"], "/readyz"


def measure(root, url, rounds):
    def request(path, data=None):
        req = urllib.request.Request(url + path, data=data, headers={"Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=60) as response:
            return response.read()

    def sample(n):
        path = root / "data/state.db"
        db = sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)
        try:
            count, low, high = db.execute(
                "SELECT count(*), min(deadline_ns), max(deadline_ns) FROM alert_state").fetchone()
            journal = db.execute("SELECT count(*) FROM alert_changes").fetchone()[0]
            pages = db.execute("PRAGMA page_count").fetchone()[0]
            size = pages * db.execute("PRAGMA page_size").fetchone()[0]
            if count != 1000 or journal != count or low != high or low != (end + n) * 10**9:
                raise ValueError((n, count, journal, low, high))
            return dict(renewals=n * count, journal=journal, allocated_bytes=size,
                        wal_bytes=Path(str(path) + "-wal").stat().st_size)
        finally:
            db.close()

    for _ in range(200):
        try:
            request("/readyz")
            break
        except OSError:
            time.sleep(.05)
    else:
        raise TimeoutError("startup")
    start = int(time.time()) - 1
    end = start + 3600

    def stamp(t):
        return dt.datetime.fromtimestamp(t, dt.timezone.utc).isoformat()

    rows = [dict(labels=dict(alertname="HighLoad", instance=f"node-{i}",
                             severity="warning" if i % 2 else "critical"),
                 startsAt=stamp(start), endsAt="DEADLINE") for i in range(1000)]
    template = json.dumps(rows).encode()
    samples = []
    for n in range(rounds + 1):
        request("/api/v2/alerts", template.replace(b"DEADLINE", stamp(end + n).encode()))
        if n in (0, 100, 500, rounds):
            samples.append(sample(n))

    window = urllib.parse.urlencode({"from": stamp(start), "to": stamp(time.time())})
    policy = """apiVersion: alertforge.io/v1alpha1
kind: RuleSet
rules:
  - name: page
    receiver: oncall
    match: '%s'
"""
    drafts = json.dumps(dict(baseline=policy % "true",
                             candidate=policy % 'labels["severity"] == "critical"')).encode()
    durations = []
    for _ in range(11):
        before = time.perf_counter()
        body = request("/api/v1/rules/compare?" + window, drafts)
        durations.append(round((time.perf_counter() - before) * 1000, 3))
        report = json.loads(body)
        if len(report["rows"]) != 1000 or report["changedRows"] != 500 or report.get("warnings"):
            raise ValueError({k: v for k, v in report.items() if k != "rows"})
    return dict(os=platform.system(), arch=platform.machine(), batch=1000, samples=samples,
                replay=dict(rows=1000, changed=500, cold_ms=durations[0], warm_ms=durations[1:],
                            median_ms=statistics.median(durations[1:])))


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("binary", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--rounds", type=int, default=1000)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        (root / "data").mkdir()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            addr = "127.0.0.1:%d" % sock.getsockname()[1]
        command, _ = configure(root, addr, "history")
        with subprocess.Popen([args.binary.resolve(), *command], cwd=root,
                              stdout=subprocess.DEVNULL) as proc:
            try:
                result = measure(root, "http://" + addr, args.rounds)
            finally:
                proc.terminate()
    args.output.write_text(json.dumps(result, indent=2) + "\n")
    print(result)
