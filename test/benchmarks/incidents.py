"""Compare shadow planning and verify closed incident evidence on local SQLite."""

import argparse
import hashlib
import json
import platform
import socket
import subprocess
import tempfile
import time
from collections import Counter
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
from http.client import HTTPConnection
from pathlib import Path


HERE = Path(__file__).resolve().parent
AF = HERE.parents[1] / "bin/alertforge"
HOST = "127.0.0.1"
GROUPS = ["worker-1", "worker-2", "worker-3", "worker-4"]
NAMES = ["HighLatency", "QueueFull", "HighCPU", "RequestErrors"]
CONTROLS = ["worker-5", "worker-6", "worker-7"]
LABELS = [{"instance": host, "alertname": name}
          for host in GROUPS + CONTROLS
          for name in (NAMES if host in GROUPS else NAMES[:1])]
VERSION = "apiVersion: alertforge.io/v1alpha1\n"
ROUTE = """  - name: {target}s
    target: {target}
    match: 'true'
    receiver: operations
    group_by: [alertname, instance]
    group_wait: 10s
    group_interval: 1s
    repeat_interval: 1h
"""


def check(ok, detail):
    if not ok:
        raise AssertionError(detail)


def configure(work, correlated):
    with socket.socket() as sock:
        sock.bind((HOST, 0))
        port = sock.getsockname()[1]
    config = VERSION + f"""kind: Configuration
server: {{listen: "{HOST}:{port}"}}
auth: {{default: {{type: none}}}}
storage:
  state: {{driver: sqlite, path: state.db}}
notifications: {{mode: shadow, policy_file: routes.yaml}}
"""
    routes = VERSION + "kind: RoutingPolicy\nroutes:\n"
    if correlated:
        config += "incidents: {policy_file: correlation.yaml, min_members: 2}\n"
        (work / "correlation.yaml").write_text(VERSION + """kind: CorrelationPolicy
rules:
  - name: by-instance
    match: 'status == "firing"'
    group_by: [instance]
    window: 10m
""")
        routes += ROUTE.format(target="incident")
    (work / "routes.yaml").write_text(routes + ROUTE.format(target="alert"))
    (work / "alertforge.yaml").write_text(config)
    return port


def wait(predicate, label, interval=0.1):
    deadline = time.monotonic() + 35
    while not predicate():
        if time.monotonic() >= deadline:
            raise TimeoutError(label)
        time.sleep(interval)


@contextmanager
def server(work, port):
    proc = subprocess.Popen([AF, "serve"], cwd=work, stdout=subprocess.DEVNULL)

    def request(path, batch=None):
        conn = HTTPConnection(HOST, port, timeout=5)
        try:
            if batch is None:
                conn.request("GET", path)
            else:
                conn.request("POST", path, json.dumps(batch), {"Content-Type": "application/json"})
            res = conn.getresponse()
            body = res.read()
            check(200 <= res.status < 300, (path, res.status, body[:300]))
            if batch is None and path != "/readyz":
                return json.loads(body)
        finally:
            conn.close()

    def ready():
        check(proc.poll() is None, "AlertForge exited during startup")
        try:
            request("/readyz")
            return True
        except ConnectionRefusedError:
            return False

    try:
        wait(ready, "startup", interval=0.005)
        yield request
    finally:
        proc.terminate()
        try:
            code = proc.wait(timeout=10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
            raise
        check(code == 0, f"server exit {code}")


def rows(api, path):
    data = []
    url = f"/api/v1/{path}?limit=20"
    page = api(url)
    while True:
        data.extend(page["data"])
        if page.get("nextCursor"):
            raise AssertionError(f"Unexpected history overflow: {path}")
        if not page.get("next"):
            return data
        page = api(f"{url}&after={page['next']}")


def snapshot(api):
    alerts = rows(api, "alerts")
    heads = rows(api, "incidents")
    decisions = {h["incident"]["id"]: rows(api, "incidents/" + h["incident"]["id"])
                 for h in heads}
    timelines = {a["id"]: rows(api, f"alerts/{a['id']}/timeline") for a in alerts}
    return alerts, heads, decisions, timelines


def verify(snapshot_data, jobs, correlated):
    alerts, heads, decisions, timelines = snapshot_data
    check(len(alerts) == len(timelines) == len(LABELS), "occurrence count")
    check(Counter(tuple(sorted(a["labels"].items())) for a in alerts)
          == Counter(tuple(sorted(labels.items())) for labels in LABELS), "input labels")
    expected = []
    for alert in alerts:
        key = alert["id"]
        events = timelines[key]
        check([e["kind"] for e in events] == ["opened", "closed"], events)
        check(events[0]["sequence"] < events[1]["sequence"], key)
        for event, status in zip(events, ["firing", "resolved"]):
            item = event["alert"]
            check(item["id"] == key and item["status"] == status
                  and item["labels"] == alert["labels"], event)
        if not correlated or alert["labels"]["instance"] in CONTROLS:
            expected.append(("alert", key))

    hosts = [h["incident"]["labels"]["instance"] for h in heads]
    check(sorted(hosts) == (GROUPS if correlated else []), hosts)
    for head in heads:
        key = head["incident"]["id"]
        history = decisions[key]
        check([d["incident"]["state"] for d in history] == ["resolved", "active"], history)
        check(history[0] == head and history[0]["sequence"] > history[1]["sequence"], key)
        for decision in history:
            incident = decision["incident"]
            host = head["incident"]["labels"]["instance"]
            check(incident["id"] == key and incident["labels"]["instance"] == host, key)
            check(sorted(m["alertName"] for m in incident["members"]) == sorted(NAMES), key)
            for m in incident["members"]:
                opening = timelines[m["occurrenceId"]][0]
                check(m["instance"] == host and m["sequence"] == opening["sequence"]
                      and opening["alert"]["labels"] == {"instance": host, "alertname": m["alertName"]}, m)
        expected.append(("incident", key))

    actual = []
    for job in jobs:
        check(job["mode"] == job["status"] == "shadow" and job["attempts"] == 0, job)
        check(len(job["subjects"]) == 1, job)
        actual.append((job["action"], job["target"], job["subjects"][0]["id"]))
    check(Counter(actual) == Counter((action, *subject) for subject in expected
                                     for action in ("open", "resolved")), actual)
    controls = {a["id"] for a in alerts if a["labels"]["instance"] in CONTROLS}
    return {"jobs": len(jobs), "by_action": dict(Counter(j["action"] for j in jobs)),
            "by_target": dict(Counter(j["target"] for j in jobs)),
            "control_jobs": sum(key in controls for _, _, key in actual)}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=Path)
    output = parser.parse_args().output
    now = datetime.now(timezone.utc)
    firing = [{"labels": labels, "startsAt": (now - timedelta(minutes=1)).isoformat(),
               "endsAt": (now + timedelta(minutes=5)).isoformat()} for labels in LABELS]
    result = {
        "versions": {"alertforge": subprocess.check_output([AF, "version"], text=True).strip(),
                     "sha256": hashlib.sha256(AF.read_bytes()).hexdigest(),
                     "python": platform.python_version(), "os": platform.system(),
                     "arch": platform.machine()},
        "conditions": {"storage": "fresh SQLite per arm", "mode": "shadow",
                       "batches": ["firing", "resolved after both arms opened"],
                       "instances": len(GROUPS), "names_per_instance": NAMES,
                       "singleton_instances": len(CONTROLS), "alerts": len(LABELS),
                       "group_by": ["alertname", "instance"], "group_wait": "10s",
                       "group_interval": "1s", "repeat_interval": "1h",
                       "correlation": "instance, min 2, window 10m, wait/stable 0s"},
    }
    with tempfile.TemporaryDirectory() as temp:
        base, candidate = [Path(temp) / name for name in ("baseline", "candidate")]
        base.mkdir()
        candidate.mkdir()
        port = configure(candidate, True)
        with server(base, configure(base, False)) as plain, server(candidate, port) as routed:
            arms = [(plain, len(LABELS)), (routed, len(GROUPS) + len(CONTROLS))]
            for api, _ in arms:
                api("/api/v2/alerts", firing)
            for api, count in arms:
                wait(lambda: len(rows(api, "notifications")) >= count, "open jobs")
                check(all(j["action"] == "open" for j in rows(api, "notifications")), "early close")
            end = datetime.now(timezone.utc).isoformat()
            closed = [dict(a, endsAt=end) for a in firing]
            for api, _ in arms:
                api("/api/v2/alerts", closed)
            for api, count in arms:
                wait(lambda: len(rows(api, "notifications")) >= 2 * count, "resolved jobs")
            result["baseline"] = verify(snapshot(plain), rows(plain, "notifications"), False)
            before = snapshot(routed)
            jobs = rows(routed, "notifications")
            result["incident_route"] = verify(before, jobs, True)
        start = time.perf_counter()
        with server(candidate, port) as restarted:
            ready = time.perf_counter()
            after = snapshot(restarted)
            read = time.perf_counter()
            check(before == after, "history changed across restart")
            check(rows(restarted, "notifications") == jobs, "outbox changed across restart")
        _, heads, histories, timelines = after
        result["recovery"] = {
            "ready_poll_ms": 5, "restart_to_ready_ms": round((ready - start) * 1000, 2),
            "first_serial_api_read_ms": round((read - ready) * 1000, 2),
            "requests": 2 + len(histories) + len(timelines),
            "incidents": len(heads), "decisions": sum(map(len, histories.values())),
            "members": sum(len(h["incident"]["members"]) for h in heads),
            "timelines": len(timelines), "events": sum(map(len, timelines.values())),
            "identical_after_restart": True,
        }
    result["job_reduction_pct"] = round(100 * (1 - result["incident_route"]["jobs"]
                                               / result["baseline"]["jobs"]), 2)
    output.parent.mkdir(exist_ok=True)
    output.write_text(json.dumps(result, indent=2) + "\n")
    print(json.dumps(result))


if __name__ == "__main__":
    main()
