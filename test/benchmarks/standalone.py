"""Compare local servers with sequential API v2 requests and disposable data."""
import argparse
import datetime as dt
import http.client
import json
import platform
import socket
import sqlite3
import statistics
import subprocess
import tempfile
import time
from pathlib import Path

import psutil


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


def run(binary, profile, size, seconds, optimized=False):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        (root / "data").mkdir()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            addr = "127.0.0.1:%d" % sock.getsockname()[1]
        args, ready = configure(root, addr, profile)
        proc = subprocess.Popen([binary, *args], cwd=root, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL)
        try:
            for _ in range(150):
                conn = http.client.HTTPConnection(addr, timeout=180 if optimized else 60)
                try:
                    conn.request("GET", ready)
                    response = conn.getresponse()
                    response.read()
                    if response.status == 200:
                        break
                except OSError:
                    pass
                conn.close()
                if proc.poll() is not None:
                    raise RuntimeError(profile + " failed to start")
                time.sleep(.05)
            else:
                raise TimeoutError(ready)
            return measure(root, profile, size, seconds, conn, psutil.Process(proc.pid), optimized)
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


def measure(root, profile, size, seconds, conn, process, optimized):
    def cpu():
        t = process.cpu_times()
        return t.user + t.system

    def sample():
        values = []
        for _ in range(5):
            time.sleep(.1)
            values.append(process.memory_info().rss)
        return dict(rss=statistics.median(values),
                    disk=sum(p.stat().st_size for p in (root / "data").rglob("*") if p.is_file()))

    start = dt.datetime.now(dt.timezone.utc).replace(microsecond=0) - dt.timedelta(seconds=2)
    alerts = [dict(labels=dict(alertname="HighLoad", instance=f"node-{i}", severity="warning"),
                   annotations={"summary": "Synthetic high load"}, startsAt=start.isoformat(),
                   endsAt="DEADLINE") for i in range(size + 1)]
    batches = [json.dumps(alerts[i:i+1000]).encode() for i in range(0, size, 1000)]

    def post(body):
        conn.request("POST", "/api/v2/alerts", body, {"Content-Type": "application/json"})
        response = conn.getresponse()
        response.read()
        return response.status

    period = len(batches) if seconds else 1

    def sweep(index, scheduled=None):
        deadline = (start + dt.timedelta(hours=2, seconds=index*period)).isoformat()
        bodies = [b.replace(b"DEADLINE", deadline.encode()) for b in batches]
        before = cpu()
        begin = time.perf_counter()
        latencies = []
        for offset, body in enumerate(bodies):
            if scheduled is not None and period > 1:
                time.sleep(max(0, scheduled + offset - time.monotonic()))
            sent = time.perf_counter()
            status = post(body)
            latencies.append(time.perf_counter()-sent)
            if status != (200 if profile == "am" else 204):
                raise RuntimeError((profile, size, index, status))
        row = dict(wall=time.perf_counter()-begin, cpu=cpu()-before, deadline=deadline)
        if scheduled is not None and period > 1:
            row["batch_seconds"] = latencies
        return row

    result = dict(profile=profile, size=size, idle=sample(), ingest=sweep(0), loaded=sample())
    beats = []
    begin = time.monotonic()
    before = cpu()
    while len(beats) < 3 or time.monotonic()-begin < seconds:
        row = sweep(len(beats)+1, begin + len(beats)*period if seconds else None)
        if seconds:
            time.sleep(max(0, begin + (len(beats)+1)*period - time.monotonic()))
            row.update(rss=process.memory_info().rss, elapsed=time.monotonic()-begin)
            if period > 1:
                row["disk"] = {p.name: p.stat().st_size for p in (root / "data").glob("state.db*") if p.is_file()}
                if (len(beats)+1)*period % 60 == 0:
                    print(json.dumps(dict(profile=profile, renewals=(len(beats)+1)*size,
                                          cpu_total=cpu()-before, **row)), flush=True)
        beats.append(row)
    result.update(beats=beats, elapsed=time.monotonic()-begin, cpu=cpu()-before, final=sample())
    if not optimized and size == 10000 and profile == "shadow":
        alerts[-1]["endsAt"] = beats[-1]["deadline"]
        result["extra_status"] = post(json.dumps(alerts[-1:]).encode())
        if result["extra_status"] != 503:
            raise RuntimeError("routing capacity changed")
    conn.request("GET", "/api/v2/alerts")
    response = conn.getresponse()
    raw = response.read()
    result["get_status"] = response.status
    if response.status == 200:
        rows = json.loads(raw)
        end = dt.datetime.fromisoformat(beats[-1]["deadline"])
        if len(rows) != size or any(dt.datetime.fromisoformat(r["endsAt"].replace("Z", "+00:00"))
                                    != end for r in rows):
            raise RuntimeError("active lease mismatch")
        result["active"] = len(rows)
    elif optimized or profile != "store" or size <= 10000 or response.status != 503:
        raise RuntimeError(("GET", response.status))
    if profile != "am":
        with sqlite3.connect(f"file:{root}/data/state.db?mode=ro", uri=True) as db:
            ns = int(dt.datetime.fromisoformat(beats[-1]["deadline"]).timestamp()) * 10**9
            result["active"], result["renewed"] = db.execute(
                "SELECT count(*),sum(deadline_ns=?) FROM alert_state", (ns,)).fetchone()
            result["journal"] = db.execute("SELECT count(*) FROM alert_changes").fetchone()[0]
            if not size == result["active"] == result["renewed"] == result["journal"]:
                raise RuntimeError("SQLite verification failed")
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("am", type=Path)
    parser.add_argument("af", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--rounds", type=int, default=3)
    parser.add_argument("--optimized", action="store_true", help="require v2 reads and use shadow routing at all sizes")
    parser.add_argument("--af-only", action="store_true")
    parser.add_argument("--sizes", nargs="+", type=int, choices=[1000, 10000, 50000, 100000])
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument("--seconds", type=int, default=0)
    modes.add_argument("--control", action="store_true", help="measure SQLite without routing at 10k")
    args = parser.parse_args()
    results = dict(system=platform.system(), arch=platform.machine(), psutil=psutil.__version__,
                   versions={}, runs=[])
    for key, path, flag in [("am", args.am, "--version"), ("af", args.af, "version")]:
        results["versions"][key] = subprocess.check_output(
            [path.resolve(), flag], stderr=subprocess.STDOUT, text=True).splitlines()[0]
    args.output.parent.mkdir(exist_ok=True, parents=True)
    for trial in range(1 if args.seconds else args.rounds):
        sizes = args.sizes or ([1000] if args.seconds else [1000, 10000, 50000, 100000])
        for n in ([10000] if args.control else sizes):
            profiles = ["store"] if args.control else ["am", "shadow" if args.optimized or n <= 10000 else "store"]
            for name in profiles[::-1] if trial % 2 else profiles:
                if args.af_only and name == "am":
                    continue
                row = run((args.am if name == "am" else args.af).resolve(), name, n, args.seconds, args.optimized)
                results["runs"].append(row)
                args.output.write_text(json.dumps(results, indent=2) + "\n")
                print(name, n, round(n/row["ingest"]["wall"]), row["final"], row.get("extra_status"),
                      row["get_status"], flush=True)
