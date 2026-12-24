"""Compare local webhook delivery before and after import (AM_BIN, task build)."""

import json
import os
import secrets
import shutil
import socket
import subprocess
import tempfile
import time
from collections import Counter
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from threading import Thread
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen


HOST = "127.0.0.1"
AM = Path(os.environ["AM_BIN"]).resolve() / "alertmanager"
AMTOOL = AM.with_name("amtool")
AF = Path(os.getenv("AF_BIN", Path(__file__).resolve().parents[2] / "bin/alertforge")).resolve()
LIVE = "alertforge.live.yaml"
GROUP_WAIT = 2
LABELS = {
    "root": dict(alertname="Other"),
    "parent": dict(alertname="Disk", team="ops", cluster="east"),
    "child-a": dict(alertname="Queue", team="ops", cluster="west"),
    "child-b": dict(alertname="Queue", team="ops", cluster="east"),
    "fan-a": dict(alertname="Fanout"),
    "fan-b": dict(alertname="Fanout"),
    "muted": dict(alertname="Maintenance"),
    "silent": dict(alertname="Discard"),
    "source": dict(alertname="Down", cluster="east"),
    "blocked": dict(alertname="Latency", cluster="east"),
    "allowed": dict(alertname="Latency", cluster="west"),
}
EXPECTED = Counter([
    ("fallback", ("root",)),
    ("ops", ("parent",)),
    ("ops", ("child-a", "child-b")),
    ("audit", ("fan-a",)),
    ("audit", ("fan-b",)),
    ("combined", ("fan-a", "fan-b")),
    ("fallback", ("source",)),
    ("fallback", ("allowed",)),
])


def fixture(directory, port):
    directory.mkdir()
    (directory / "path.tmpl").write_text(
        '{{ define "synthetic.path" }}{{ .GroupLabels.alertname | toLower }}{{ end }}')
    source = directory / "alertmanager.yml"
    source.write_text(f"""templates: ['*.tmpl']
route:
  receiver: fallback  # synthetic-private-comment
  group_by: [alertname]
  group_wait: {GROUP_WAIT}s
  group_interval: 5s
  repeat_interval: 1h
  labels:
    scope: global
    channel: '{{{{ .GroupLabels.alertname | toLower }}}}'
  routes:
    - receiver: ops
      labels:
        scope: operations
      matchers: ['team="ops"']
      group_by: [cluster]
      routes:
        - matchers: ['alertname="Queue"']
          group_by: [alertname]
    - receiver: ops
      matchers: ['alertname="Fanout"']
      active_time_intervals: [never]
      mute_time_intervals: [always, never]
      continue: true
    - receiver: audit
      matchers: ['alertname="Fanout"']
      group_by: ['...']
      continue: true
    - receiver: combined
      matchers: ['alertname="Fanout"']
    - receiver: ops
      matchers: ['alertname="Maintenance"']
      mute_time_intervals: [always]
    - receiver: discard
      matchers: ['alertname="Discard"']
time_intervals:
  - name: never
    time_intervals:
      - years: ['2000']
  - name: always
    time_intervals:
      - times:
          - start_time: '00:00'
            end_time: '24:00'
inhibit_rules:
  - source_matchers: ['alertname="Down"']
    target_matchers: ['alertname="Latency"']
    equal: [cluster]
receivers:
  - name: discard
  - name: fallback
    webhook_configs:
      - url: 'http://{HOST}:{port}/fallback/{{{{ template "synthetic.path" . }}}}'
  - name: ops
    webhook_configs:
      - url: http://{HOST}:{port}/ops
  - name: audit
    webhook_configs:
      - url: http://{HOST}:{port}/audit
  - name: combined
    webhook_configs:
      - url: http://{HOST}:{port}/combined
""")
    return source


class Sink(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        self.server.events.append((self.path, self.rfile.read(int(self.headers["Content-Length"]))))
        self.send_response(200)
        self.end_headers()


def labels(values):
    return tuple(sorted((k, v) for k, v in values.items() if k != "alertforge_source"))


def normalize(events, status):
    groups = Counter()
    deliveries = Counter()
    for path, raw in events:
        body = json.loads(raw)
        if body["status"] != status:
            raise AssertionError(f"expected {status} notification")
        receiver = body["receiver"]
        members = tuple(sorted((a["labels"]["instance"], a["status"], labels(a["labels"]))
                               for a in body["alerts"]))
        groups[receiver, tuple(m[0] for m in members)] += 1
        deliveries[path, receiver, body["status"], labels(body["groupLabels"]), labels(body["routeLabels"]), members] += 1
    expected = EXPECTED.copy()
    if status == "resolved":
        del expected["fallback", ("allowed",)]
        expected["fallback", ("allowed", "blocked")] = 1
    if groups != expected:
        raise AssertionError(f"missing groups: {expected - groups}; unexpected: {groups - expected}")
    return deliveries


@contextmanager
def server(directory, sink, baseline, feature=None):
    with socket.socket() as sock:
        sock.bind((HOST, 0))
        address = f"{HOST}:{sock.getsockname()[1]}"
    if baseline:
        args = [AM, "--cluster.listen-address=", f"--web.listen-address={address}",
                "--storage.path=state", "--config.file=alertmanager.yml"]
        if feature:
            args.append("--enable-feature=" + feature)
    else:
        config = directory / LIVE
        text = config.read_text()
        if "127.0.0.1:9093" not in text:
            raise ValueError(f"unexpected listen address in {config}")
        config.write_text(text.replace("127.0.0.1:9093", address))
        args = [AF, "serve", "--config", LIVE]
    base = f"http://{address}"
    ready = base + ("/-/ready" if baseline else "/readyz")
    sink.events = []
    with subprocess.Popen(args, cwd=directory) as proc:
        def check_alive():
            if proc.poll() is not None:
                raise RuntimeError(f"{args[0]} exited with {proc.returncode}")

        try:
            deadline = time.monotonic() + 20
            while True:
                check_alive()
                try:
                    with urlopen(ready, timeout=1):
                        break
                except OSError:
                    if time.monotonic() >= deadline:
                        raise TimeoutError(ready)
                    time.sleep(0.1)

            def collect(offset, count):
                deadline = time.monotonic() + 20
                while len(sink.events) < offset + count and time.monotonic() < deadline:
                    check_alive()
                    time.sleep(0.1)
                time.sleep(GROUP_WAIT + 1)
                check_alive()
                return sink.events[offset:]

            yield base, collect
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()


def post(base, alerts, token=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    request = Request(base + "/api/v2/alerts", json.dumps(alerts).encode(), headers)
    with urlopen(request, timeout=5):
        pass


def public_routes(base, baseline):
    def run(*args):
        return subprocess.check_output([AMTOOL, "--alertmanager.url=" + base, "config", *args],
                                       text=True, timeout=10).strip()

    original = run("show")
    if not baseline:
        for forbidden in ("webhook_configs", HOST, "synthetic-private-comment", "*.tmpl"):
            if forbidden in original:
                raise AssertionError("private receiver settings or comments exposed in status")
        for required in ("inhibit_rules:", "time_intervals:", "resolve_timeout:", "group_by:"):
            if required not in original:
                raise AssertionError(f"status missing {required}")
    tree = run("routes", "show")
    for query, want in [(["alertname=Fanout"], "ops,audit,combined"),
                        (["alertname=Queue", "team=ops"], "ops"),
                        (["alertname=Other"], "fallback")]:
        if run("routes", "test", *query) != want:
            raise AssertionError(f"remote route selection failed for {query}")
    return tree


def api_groups(base):
    with urlopen(base + "/api/v2/receivers", timeout=5) as response:
        names = [r["name"] for r in json.load(response)]
    if names != ["discard", "fallback", "ops", "audit", "combined"]:
        raise AssertionError(f"receiver order changed: {names}")
    with urlopen(base + "/api/v2/alerts", timeout=5) as response:
        alerts = {a["labels"]["instance"]: a for a in json.load(response)}
    source = alerts["source"]["fingerprint"]
    if alerts["blocked"]["status"]["inhibitedBy"] != [source] or alerts["allowed"]["status"]["inhibitedBy"]:
        raise AssertionError("incorrect inhibition source")
    for name in ("muted", "fan-a", "fan-b"):
        if alerts[name]["status"]["state"] != "active" or alerts[name]["status"]["mutedBy"]:
            raise AssertionError("route mute leaked into flat alert")
    result = Counter()
    for query, count in [("", 11), ("?muted=false", 9), ("?active=false", 1)]:
        with urlopen(base + "/api/v2/alerts/groups" + query, timeout=5) as response:
            groups = json.load(response)
        if len(groups) != count:
            raise AssertionError(f"{query}: expected {count} groups, got {len(groups)}")
        for group in groups:
            members = []
            for alert in group["alerts"]:
                name = alert["labels"]["instance"]
                status = alert["status"]
                if name == "blocked" and status["inhibitedBy"] != [source]:
                    raise AssertionError("incorrect group inhibition source")
                members.append((name, status["state"], tuple(status["mutedBy"]),
                                tuple(r["name"] for r in alert["receivers"])))
            result[query, group["receiver"]["name"], labels(group["labels"]),
                   labels(group["routeLabels"]), tuple(sorted(members))] += 1
    return result


def exercise(directory, sink, baseline):
    with server(directory, sink, baseline) as (base, collect):
        tree = public_routes(base, baseline)
        now = datetime.now(timezone.utc)
        alerts = [dict(labels=dict(values, instance=name), startsAt=now.isoformat(),
                       endsAt=(now + timedelta(minutes=10)).isoformat())
                  for name, values in LABELS.items()]
        deliveries = Counter()
        for status in ("firing", "resolved"):
            if status == "resolved":
                end = datetime.now(timezone.utc).isoformat()
                for alert in alerts:
                    alert["endsAt"] = end
            offset = len(sink.events)
            post(base, alerts)
            deliveries.update(normalize(collect(offset, sum(EXPECTED.values())), status))
            if status == "firing":
                groups = api_groups(base)
    return tree, groups, deliveries


def compare_modes(work, sink):
    for mode, feature in [("fallback", None), ("classic", "classic-mode"), ("utf8-strict", "utf8-strict-mode")]:
        directory = work / mode
        directory.mkdir()
        source = directory / "alertmanager.yml"
        source.write_text("route: {receiver: sink}\nreceivers: [{name: sink}]\n")
        output = work / (mode + "-out")
        subprocess.run([AF, "import-alertmanager", "--file", source, "--output", output,
                        "--matcher-mode", mode], check=True, timeout=20)
        for folder, baseline in [(directory, True), (output, False)]:
            with server(folder, sink, baseline, feature) as (base, _):
                for path, key in [("alerts", "filter"), ("alerts/groups", "filter"),
                                  ("receivers", "receiver_matchers"), ("silences", "filter")]:
                    for expr, valid in [('team=', mode != "utf8-strict"),
                                        ('"имя команды"="東京"', mode != "classic"),
                                        ('team=~"["', False), ('team!="ops"', True)]:
                        url = base + "/api/v2/" + path + "?" + urlencode({key: expr})
                        try:
                            with urlopen(url, timeout=5) as response:
                                status = response.status
                        except HTTPError as exc:
                            status = exc.code
                        if status != (200 if valid else 400):
                            raise AssertionError((mode, baseline, path, expr, status))
    print("migration: filter syntax agrees across three matcher modes and four resources")


def replace_line(path, old, new):
    lines = path.read_text().splitlines()
    if lines.count(old) != 1:
        raise ValueError(f"expected exactly one {old!r} in {path.name}")
    lines[lines.index(old)] = new
    path.write_text("\n".join(lines) + "\n")


def compare_sources(work, sink):
    directory = work / "wide"
    directory.mkdir()
    source = directory / "alertmanager.yml"
    keys = {f"key{i:02}": "shared" for i in range(50)}
    routes = [dict(receiver="last" if i == 499 else "fallback",
                   matchers=[f'alertname="Route{i}"']) for i in range(500)]
    source.write_text(json.dumps({
        "route": dict(receiver="fallback", group_by=list(keys), group_wait=f"{GROUP_WAIT}s",
                      group_interval="5s", repeat_interval="1h", routes=routes),
        "receivers": [dict(name=name, webhook_configs=[dict(url=f"http://{HOST}:{sink.server_port}/{name}")])
                      for name in ("fallback", "last")],
    }))
    common = dict(keys, alertname="Route499")
    subprocess.run([AMTOOL, "config", "routes", "test", f"--config.file={source}",
                    "--verify.receivers=last", *(f"{k}={v}" for k, v in common.items())],
                   check=True, timeout=30)
    output = work / "wide-imported"
    subprocess.run([AF, "import-alertmanager", "--file", source, "--output", output],
                   check=True, timeout=30)
    batches = {"east": ("a", "b"), "west": ("c", "control")}
    sources = []
    for name in batches:
        token = output / f"{name}.token"
        token.write_text(secrets.token_hex(32))
        sources.append(dict(id=name, token_file=token.name))
    replace_line(output / LIVE, "  ingest: {type: none, source_id: prometheus}",
                 "  ingest: " + json.dumps(dict(type="bearer", sources=sources)))
    scoped = shutil.copytree(output, work / "wide-scoped")
    replace_line(scoped / "routing.yaml", "group_by_source: false", "group_by_source: true")

    def run(folder, expected):
        baseline = folder == directory
        groups = Counter()
        with server(folder, sink, baseline) as (base, collect):
            now = datetime.now(timezone.utc)
            for name, instances in batches.items():
                alerts = [dict(labels=dict(common, instance=i, key49="other" if i == "control" else "shared"),
                               startsAt=now.isoformat(),
                               endsAt=(now + timedelta(minutes=10)).isoformat()) for i in instances]
                post(base, alerts, None if baseline else (folder / f"{name}.token").read_text())
            for path, raw in collect(0, sum(expected.values())):
                body = json.loads(raw)
                if (path, body["receiver"], body["status"]) != ("/last", "last", "firing"):
                    raise AssertionError(f"{folder.name}: unexpected webhook")
                members = []
                for alert in body["alerts"]:
                    values = alert["labels"]
                    instance = values["instance"]
                    group = dict(keys, key49="other" if instance == "control" else "shared")
                    if alert["status"] != "firing" or labels(body["groupLabels"]) != labels(group):
                        raise AssertionError(f"{folder.name}: unexpected status or group labels for {instance}")
                    if not baseline and instance not in batches.get(values.get("alertforge_source"), ()):
                        raise AssertionError(f"{folder.name}: incorrect source for {instance}")
                    members.append(instance)
                groups[tuple(sorted(members))] += 1
        if groups != expected:
            raise AssertionError(f"{folder.name}: missing {expected - groups}; unexpected {groups - expected}")
        return groups

    baseline = run(directory, Counter([("a", "b", "c"), ("control",)]))
    run(output, baseline)
    run(scoped, Counter([("a", "b"), ("c",), ("control",)]))
    print("migration: 500 siblings, 50 grouping labels, shared and source-scoped memberships agree")


def main():
    for binary in (AM, AMTOOL):
        version = subprocess.check_output([binary, "--version"], stderr=subprocess.STDOUT, text=True)
        if not version.startswith(f"{binary.name}, version 0.35.1 "):
            raise ValueError(f"expected {binary.name} v0.35.1, got {version}")
    with tempfile.TemporaryDirectory() as tmp, HTTPServer((HOST, 0), Sink) as sink:
        work = Path(tmp).resolve()
        source = fixture(work / "source", sink.server_port)
        output = work / "imported"
        thread = Thread(target=sink.serve_forever)
        thread.start()
        try:
            expected = exercise(source.parent, sink, True)
            subprocess.run([AF, "import-alertmanager", "--file", source, "--output", output],
                           check=True, timeout=30)
            source.parent.rename(work / "offline")
            actual = exercise(output, sink, False)
            compare_sources(work, sink)
            compare_modes(work, sink)
        finally:
            sink.shutdown()
            thread.join()
        for surface, want, got in zip(("remote tree", "API groups", "deliveries"), expected, actual):
            if want != got:
                raise AssertionError(f"{surface}: expected {want!r}, got {got!r}")
        print("migration: firing and resolved groups, suppression, route labels and webhook paths agree")


if __name__ == "__main__":
    main()
