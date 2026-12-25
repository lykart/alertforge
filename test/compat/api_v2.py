#!/usr/bin/env python3
"""Compare real HTTP responses against the pinned API v2 difference matrix."""

from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
import hashlib
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time


AM = Path(os.environ["AM_BIN"]).resolve() / "alertmanager"
AF = Path(os.getenv("AF_BIN", "bin/alertforge")).resolve()
ALERTS = "/api/v2/alerts"


def request(address, method, path, body=None):
    conn = HTTPConnection(address, timeout=3)
    try:
        conn.request(method, path, body, {"Content-Type": "application/json"})
        response = conn.getresponse()
        return response.status, response.read()
    finally:
        conn.close()


@contextmanager
def server(binary, root):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{sock.getsockname()[1]}"
    config = root / (binary.name + ".yaml")
    if binary == AM:
        config.write_text("route: {receiver: sink, group_by: [alertname]}\nreceivers: [{name: sink}]\n")
        args = [f"--config.file={config}", f"--web.listen-address={address}",
                "--cluster.listen-address=", f"--storage.path={root / 'am'}"]
        ready = "/-/ready"
    else:
        (root / "routes.yaml").write_text("""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: synthetic
    target: alert
    match: 'true'
    receiver: sink
    group_by: [alertname]
    group_wait: 1s
    group_interval: 4s
    repeat_interval: 1h
""")
        config.write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{address}", alertmanager_ingest: true}}
storage:
  state: {{driver: sqlite, path: "{root / 'state.db'}"}}
auth:
  default: {{type: none}}
  silences: {{type: none}}
  reload: {{type: none}}
notifications:
  mode: shadow
  policy_file: routes.yaml
""")
        args = ["serve", "--config", config]
        ready = "/readyz"
    with subprocess.Popen([binary, *args], cwd=root, stdout=subprocess.DEVNULL) as proc:
        try:
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline and proc.poll() is None:
                try:
                    status, _ = request(address, "GET", ready)
                except ConnectionRefusedError:
                    status = None
                if status == 200:
                    yield address
                    return
                time.sleep(0.05)
            raise RuntimeError(f"{binary.name} did not become ready")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def instant(value):
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def compare(am, af):
    for method, path in (("GET", "/-/healthy"), ("HEAD", "/-/healthy"),
                         ("GET", "/-/ready"), ("HEAD", "/-/ready"), ("POST", "/-/reload")):
        expected = request(am, method, path)
        actual = request(af, method, path)
        check(expected[0] == 200 and actual == expected, f"{method} {path}: {expected} vs {actual}")
        print(f"management: {method} {path} status and body match")

    def case(name, method, path, expected, payload=None):
        paths = path if isinstance(path, tuple) else (path, path)
        payloads = payload if isinstance(payload, tuple) else (payload, payload)
        responses = []
        for host, url, data in zip((am, af), paths, payloads):
            body = data if isinstance(data, bytes) else (
                json.dumps(data, ensure_ascii=False).encode() if data is not None else None)
            responses.append(request(host, method, url, body))
        codes = tuple(code for code, _ in responses)
        print(f"{name}: {method} {path} baseline={codes[0]} observed={codes[1]}")
        check(codes == expected, f"{name}: expected {expected}, got {codes}")
        upstream, observed = (data for _, data in responses)
        if method == "POST" and path == ALERTS and codes == (200, 200):
            check(upstream == observed == b"", f"{name}: expected empty acknowledgement")
            return
        if method == "DELETE":
            check(observed == upstream, f"{name}: mismatched acknowledgement")
            return
        return json.loads(upstream), json.loads(observed)

    def state(name, am_names, af_names, status="firing"):
        baseline, active = case(name, "GET", ALERTS, (200, 200))
        expected = set(af_names)
        if status == "resolved":
            expected.remove("Latency")
        check([a["fingerprint"] for a in active] == sorted(a["fingerprint"] for a in active),
              "wrong fingerprint order")
        check(sorted(a["labels"]["alertname"] for a in active) == sorted(expected), "wrong active set")
        for item in active:
            peer, = [a for a in baseline if a["labels"] == item["labels"]]
            for key in ("fingerprint", "annotations", "receivers", "status"):
                check(item.get(key) == peer.get(key), f"{name}: {key} {item.get(key)} != {peer.get(key)}")
            if item["labels"]["alertname"] == "Latency":
                check(item.get("generatorURL") == peer["generatorURL"], "generatorURL mismatch")
                for key in ("startsAt", "endsAt"):
                    check(instant(item[key]) == instant(peer[key]), f"wrong {key}")
        deadline = time.monotonic() + 5
        while True:
            code, data = request(af, "GET", "/api/v1/alerts")
            check(code == 200, "native read unavailable")
            native = json.loads(data)["data"]
            if len(native) >= len(af_names) and any(
                row["labels"]["alertname"] == "Latency" and row["status"] == status
                and row["annotations"] == alert["annotations"] for row in native
            ):
                break
            check(time.monotonic() < deadline, f"{name}: native history did not converge")
            time.sleep(0.05)
        views = []
        for rows, names in [(baseline, am_names), (native, af_names)]:
            actual = sorted(row["labels"]["alertname"] for row in rows)
            check(actual == sorted(names), f"{name}: expected {names}, got {actual}")
            views.append({row["labels"]["alertname"]: row for row in rows})
        print(f"  baseline active={sorted(views[0])} native history={sorted(views[1])} Latency={status}")
        return views

    now = datetime.now(timezone.utc).replace(microsecond=0)

    def stamp(seconds):
        return (now + timedelta(seconds=seconds)).isoformat().replace("+00:00", "Z")

    alert = dict(labels={"alertname": "Latency", "zone": "東京"},
                 annotations={"summary": "high Δ"}, generatorURL="https://example.invalid/graph",
                 startsAt=stamp(-60), endsAt=stamp(300))
    implicit = {"labels": {"alertname": "Errors"}}
    names = ["Latency", "Errors"]
    identities = None
    for step in ("batch", "retry", "renew"):
        if step == "renew":
            alert.update(annotations={"summary": "higher Δ"}, endsAt=stamp(600))
        batch = [alert] if step == "renew" else [alert, implicit]
        case(step, "POST", ALERTS, (200, 200), batch)
        upstream, native = state(step + "-state", names, names)
        current = [(view[key]["fingerprint"], instant(view[key]["startsAt"]))
                   for view in (upstream, native) for key in names]
        check(identities is None or identities == current, f"{step}: identity or start changed")
        identities = current
        for view, lease in [(upstream, "endsAt"), (native, "validUntil")]:
            row = view["Latency"]
            check(row["labels"] == alert["labels"] and row["annotations"] == alert["annotations"],
                  f"{step}: UTF-8 data mismatch")
            check(instant(row["startsAt"]) == instant(alert["startsAt"]) and
                  instant(row[lease]) == instant(alert["endsAt"]), f"{step}: wrong period")
            check(instant(view["Errors"][lease]) > instant(view["Errors"]["startsAt"]),
                  "missing inferred lease")
        check(upstream["Latency"]["generatorURL"] == alert["generatorURL"] and
              "generatorURL" not in native["Latency"], "generatorURL contract changed")
        check(all(row["status"] == "firing" and row["sourceId"] == "anonymous"
                  for row in native.values()), "unexpected native state")

    for query in ("filter=alertname%3DLatency", "filter=alertname%3D~Lat.*&filter=zone!%3Dother&receiver=sink"):
        for filtered in case("filter", "GET", ALERTS + "?" + query, (200, 200)):
            check([a["labels"] for a in filtered] == [alert["labels"]], "wrong filtered alerts")
    deadline = time.monotonic() + 5
    while True:
        views = case("groups", "GET", ALERTS + "/groups", (200, 200))
        if all(len(groups) == 2 for groups in views):
            break
        check(time.monotonic() < deadline, "groups did not converge")
        time.sleep(0.05)
    for groups in views:
        check(sorted(g["labels"]["alertname"] for g in groups) == sorted(names) and
              all(g["receiver"]["name"] == "sink" and len(g["alerts"]) == 1 and
                  g["labels"] == {"alertname": g["alerts"][0]["labels"]["alertname"]}
                  for g in groups), "wrong group membership")
    for receivers in case("receivers", "GET", "/api/v2/receivers", (200, 200)):
        check([r["name"] for r in receivers] == ["sink"], "wrong receivers")
    for path in (ALERTS, ALERTS + "/groups"):
        for query in ("active=false&active=yes", "active=nope", "active=", "filter=%zz", "receiver=wrong&receiver=sink"):
            expected, actual = case("query-binder", "GET", path + "?" + query, (200, 200))
            check(len(actual) == len(expected), f"wrong selection for {query}")
        for query in ("filter=%3D", "receiver=%5B", "receiver_matchers=%3D"):
            expected, actual = case("filter-error", "GET", path + "?" + query, (400, 400))
            check(actual == expected, f"wrong error for {query}: {actual!r} != {expected!r}")
    statuses = case("status", "GET", "/api/v2/status", (200, 200))
    af_version = subprocess.check_output([AF, "version"], text=True).strip().split()[1]
    for status, expected_version in zip(statuses, ("0.35.1", af_version)):
        check(status["versionInfo"]["version"] == expected_version, "wrong server version")
        check(status["cluster"]["status"] == "disabled", "unexpected cluster topology")
    projection = json.loads(statuses[1]["config"]["original"])
    check(projection["route"] == {"receiver": "sink", "group_by": ["alertname"]},
          "missing default route in Grafana status projection")

    silences = "/api/v2/silences"
    silence = dict(matchers=[dict(name="alertname", value="Latency", isRegex=False, isEqual=True)],
                   startsAt=stamp(-1), endsAt=stamp(600), createdBy="fixture", comment="initial")
    created = case("create", "POST", silences, (200, 200), silence)
    ids = tuple(row["silenceID"] for row in created)
    check(all(ids), "missing silence ID")
    paths = tuple("/api/v2/silence/" + sid for sid in ids)

    def check_silence(row, sid, comment, state):
        check(row["id"] == sid and row["createdBy"] == silence["createdBy"] and
              row["comment"] == comment and row["status"]["state"] == state,
              f"expected {state} silence {sid} with comment {comment}")

    def suppression(name, muted):
        deadline = time.monotonic() + 5
        while True:
            views = case(name, "GET", ALERTS, (200, 200))
            for rows, sid in zip(views, ids):
                actual = {row["labels"]["alertname"]: (row["status"]["state"],
                                                       row["status"]["silencedBy"]) for row in rows}
                expected = {"Latency": ("suppressed", [sid]) if muted else ("active", []),
                            "Errors": ("active", [])}
                if actual != expected:
                    check(time.monotonic() < deadline, f"{name}: expected {expected}, got {actual}")
                    time.sleep(0.05)
                    break
            else:
                return

    active = case("lookup", "GET", paths, (200, 200))
    for row, sid in zip(active, ids):
        check_silence(row, sid, "initial", "active")
    suppression("suppressed", True)
    updates = tuple(dict(silence, id=sid, startsAt=row["startsAt"], comment="changed")
                    for row, sid in zip(active, ids))
    updated = case("update", "POST", silences, (200, 200), updates)
    check(tuple(row["silenceID"] for row in updated) == ids, "silence replaced")
    for rows, sid in zip(case("silences", "GET", silences, (200, 200)), ids):
        check(len(rows) == 1, "expected one silence")
        check_silence(rows[0], sid, "changed", "active")
    case("expire", "DELETE", paths, (200, 200))
    for row, sid in zip(case("expired", "GET", paths, (200, 200)), ids):
        check_silence(row, sid, "changed", "expired")
    suppression("released", False)

    case("empty", "POST", ALERTS, (200, 200), [])
    case("null-batch", "POST", ALERTS, (200, 200), b"null")
    candidate = {"labels": {"alertname": "MustNotCommit"}}
    for name, payload, status, code in [
        ("missing-body", b"", 422, 602),
        ("malformed", b"[", 400, 400),
        ("not-array", {}, 400, 400),
        ("missing-labels", [candidate, {}], 422, 602),
        ("null-labels", [candidate, {"labels": None}], 422, 602),
        ("wrong-labels", [candidate, {"labels": []}], 400, 400),
        ("wrong-value", [candidate, {"labels": {"job": 1}}], 400, 400),
        ("invalid-start", [candidate, dict(candidate, startsAt="bad")], 400, 400),
        ("invalid-url", [candidate, dict(candidate, generatorURL="bad url")], 422, 601),
    ]:
        expected, actual = case(name, "POST", ALERTS, (status, status), payload)
        check(expected == actual and actual["code"] == code, f"{name}: {expected} != {actual}")
    mixed = [{"labels": {"alertname": "Valid"}}, {"labels": {}}]
    for error in case("mixed", "POST", ALERTS, (400, 400), mixed):
        check(error == "at least one label pair required", "wrong validation error")
    names.append("Valid")
    state("partial-ingest", names, names)
    case("resolve", "POST", ALERTS, (200, 200), [dict(alert, endsAt=stamp(-1))])
    _, native = state("resolved", ["Errors", "Valid"], names, "resolved")
    check(native["Latency"]["status"] == "resolved" and
          instant(native["Latency"]["endsAt"]) == instant(stamp(-1)), "resolution missing")
    future = [
        dict(labels={"alertname": "Future"}, startsAt=stamp(120), endsAt=stamp(600)),
        dict(labels={"alertname": "EndOnly"}, endsAt=stamp(600)),
        dict(labels={"alertname": "FutureLease"}, startsAt=stamp(120)),
        dict(labels={"alertname": "Implicit", "empty": None}, annotations=None,
             startsAt=None, endsAt="0001-01-01T00:00:00Z", extra=True),
    ]
    invalid = [
        dict(candidate, startsAt=stamp(900)),
        dict(candidate, startsAt=stamp(-10), endsAt=stamp(-20)),
        {"labels": {"": "bad"}},
        dict(candidate, annotations={"": "bad"}),
    ]
    expected, actual = case("multiple-errors", "POST", ALERTS, (400, 400), invalid + future)
    check(expected == actual and len(actual.splitlines()) == len(invalid), "wrong error order")
    starts = {}
    for step in ("initial", "retry"):
        if step == "retry":
            case("future-retry", "POST", ALERTS, (200, 200), future)
        for i, rows in enumerate(case(step + "-periods", "GET", ALERTS, (200, 200))):
            view = {a["labels"]["alertname"]: a for a in rows}
            check(set(view) == {"Errors", "Valid", "Future", "EndOnly", "FutureLease", "Implicit"},
                  f"{step}: unexpected active set {view.keys()}")
            for name in ("Future", "EndOnly", "FutureLease", "Implicit"):
                row = view[name]
                start, updated, end = map(instant, (row["startsAt"], row["updatedAt"], row["endsAt"]))
                if name in ("Future", "EndOnly"):
                    check(end == instant(stamp(600)), "wrong explicit lease")
                else:
                    check(abs((end - updated).total_seconds() - 300) < 0.01, "wrong default lease")
                if name != "Implicit":
                    check(start == instant(stamp(600 if name == "EndOnly" else 120)),
                          f"{step}: wrong reported start for {name}: {start}")
                else:
                    check(start <= updated, "period starts after observation")
                check(start == starts.setdefault((i, name), start), "retry changed start")
    case("end-only-resolution", "POST", ALERTS, (200, 200),
         [dict(implicit, endsAt=datetime.now(timezone.utc).isoformat())])
    for rows in case("end-only-state", "GET", ALERTS, (200, 200)):
        check(all(a["labels"] != implicit["labels"] for a in rows), "missing inferred resolution")
    wide = {f"k{i}": "x" for i in range(10000)}
    wide["k" * 257] = "v" * 16385
    batch = [dict(labels={"alertname": "Wide", "instance": str(i)}) for i in range(1000)]
    batch.append(dict(labels=dict(wide, alertname="Wide"), annotations=wide))
    payload = json.dumps(batch).encode().rjust(2**21 + 1)
    case("wide-batch", "POST", ALERTS, (200, 200), payload)
    views = case("wide-read", "GET", ALERTS + "?filter=alertname%3DWide", (200, 200))
    for rows in views:
        check(len(rows) == len(batch), "truncated batch")
        row, = [a for a in rows if "instance" not in a["labels"]]
        check(row["labels"] == batch[-1]["labels"] and row["annotations"] == wide, "truncated metadata")
    print("PASS: API v2 differential checks")


def periods(am, root):
    now = datetime.now(timezone.utc).replace(microsecond=123000)

    def stamp(seconds):
        return (now + timedelta(seconds=seconds)).isoformat()

    previous = {}

    def step(name, start, end, expected, note):
        labels = {"alertname": name}
        body = json.dumps([dict(labels=labels, startsAt=stamp(start), endsAt=stamp(end),
                                annotations={"summary": note},
                                generatorURL=f"https://example.invalid/{note}")])
        for host in (am, af):
            before = datetime.now(timezone.utc) - timedelta(milliseconds=1)
            check(request(host, "POST", ALERTS, body) == (200, b""), f"{name}: POST")
            code, data = request(host, "GET", ALERTS)
            rows = [r for r in json.loads(data) if r["labels"] == labels]
            check(code == 200 and len(rows) == int(expected is not None), f"{name}: {rows}")
            if rows:
                row, = rows
                actual = tuple(instant(row[k]) for k in ("startsAt", "endsAt"))
                check(actual == tuple(instant(stamp(s)) for s in expected), f"{name}: {row}")
                updated = instant(row["updatedAt"])
                check(before <= updated <= datetime.now(timezone.utc) and
                      updated >= previous.get((host, name), before), f"{name}: stale updatedAt")
                previous[host, name] = updated
                check(row["annotations"] == {"summary": note} and
                      row["generatorURL"].endswith("/" + note), f"{name}: stale metadata")
        print(f"periods {name} ({start},{end}) -> {expected}: OK")

    with server(AF, root) as af:
        step("Overlap", -60, 600, (-60, 600), "open")
        step("Overlap", -10, 900, (-60, 900), "extend")
        step("Reverse", -10, 300, (-10, 300), "open")
        step("Reverse", -60, 600, (-60, 600), "earlier")
        step("Reopen", -60, -30, None, "closed")
    with server(AF, root) as af:
        step("Overlap", -60, -1, None, "close")
        step("Reopen", -60, 600, (-60, 600), "reopened")
        step("Reverse", -60, 600, (-60, 600), "earlier")
        step("Reverse", -60, -1, None, "close")
        step("Short", -60, 900, (-60, 900), "long")
        step("Short", -60, 90, (-60, 900), "short")
        step("Short", -60, -1, None, "close")
        step("Short", -60, -1, None, "close")


if __name__ == "__main__":
    version = subprocess.check_output([AM, "--version"], stderr=subprocess.STDOUT, text=True)
    if not version.startswith("alertmanager, version 0.35.1 "):
        raise SystemExit("Expected Alertmanager v0.35.1")
    print("api-v2-v1", version.splitlines()[0])
    for binary in (AM, AF):
        print(binary.name, hashlib.sha256(binary.read_bytes()).hexdigest())
    with tempfile.TemporaryDirectory() as work:
        with server(AM, Path(work)) as baseline:
            with server(AF, Path(work)) as observed:
                compare(baseline, observed)
            periods(baseline, Path(work))
