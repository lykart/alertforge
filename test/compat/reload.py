"""Exercise live configuration reload on a single SQLite process after task build."""

import json
import secrets
import signal
import socket
import subprocess
import tempfile
import time
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from threading import Thread
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

from ha import AF, HOST, firing, request, stop, wait


class Webhook(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        for alert in body["alerts"]:
            self.server.events.append((alert["labels"]["alertname"], body["receiver"], self.path))
        self.send_response(200)
        self.end_headers()


def exercise(stack, work):
    sink = stack.enter_context(HTTPServer((HOST, 0), Webhook))
    sink.events = []
    thread = Thread(target=sink.serve_forever, daemon=True)
    thread.start()
    stack.callback(thread.join)
    stack.callback(sink.shutdown)
    webhook = f"http://{HOST}:{sink.server_port}"

    def receivers(path):
        (work / "receivers.yaml").write_text(f"""route: {{receiver: primary}}
receivers:
  - name: primary
    webhook_configs:
      - url: {webhook}/primary
  - name: backup
    webhook_configs:
      - url: {webhook}{path}
""")

    def policy(receiver):
        (work / "routes.yaml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: synthetic
    target: alert
    match: 'true'
    receiver: {receiver}  # private operator note
    group_by: [alertname]
    group_wait: 1s
    group_interval: 4s
    repeat_interval: 1h
""")

    with socket.socket() as sock:
        sock.bind((HOST, 0))
        address = f"{HOST}:{sock.getsockname()[1]}"
    base = "http://" + address
    token = secrets.token_hex(32)
    (work / "token").write_text(token)
    config = work / "alertforge.yaml"

    def configure(listen):
        config.write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{listen}"}}
auth:
  ingest: {{type: none, source_id: synthetic}}
  api: {{type: none}}
  reload:
    type: bearer
    sources: [{{id: operator, token_file: token}}]
storage:
  state: {{driver: sqlite, path: state.db}}
notifications:
  mode: live
  policy_file: routes.yaml
  receivers_file: receivers.yaml
  external_url: {base}
""")

    configure(address)
    receivers("/backup")
    policy("primary")
    proc = subprocess.Popen([AF, "serve", "--config", config], cwd=work)
    stack.callback(stop, proc)

    def alive():
        if proc.poll() is not None:
            raise RuntimeError(f"Original PID {proc.pid} exited with {proc.returncode}")

    def ready():
        alive()
        try:
            request(base + "/readyz")
            return True
        except URLError:
            return False

    def reload(expected, credential=token):
        headers = {"Authorization": "Bearer " + credential} if credential else {}
        req = Request(base + "/-/reload", headers=headers, method="POST")
        try:
            with urlopen(req, timeout=10) as response:
                status = response.status
        except HTTPError as error:
            status = error.code
            error.close()
        alive()
        assert status == expected, (status, expected)

    def deliver(name, receiver, path):
        alive()
        request(base + "/api/v2/alerts", [firing(name)])
        wait(lambda: any(n == name for n, _, _ in sink.events), f"webhook for {name}")
        actual = {(r, p) for n, r, p in sink.events if n == name}
        assert actual == {(receiver, path)}, (name, actual)
        alive()

    wait(ready, "SQLite readiness")
    def status():
        info = json.loads(request(base + "/api/v2/status"))
        return info["uptime"], json.loads(info["config"]["original"])["route"]["receiver"]

    started, initial = status()
    assert initial == "primary"

    def active_policy(receiver):
        documents = json.loads(request(base + "/api/v1/policies"))
        assert documents["correlation"] == ""
        routing = documents["routing"]
        assert f"receiver: {receiver}" in routing
        assert "private operator note" not in routing and webhook not in routing

    active_policy("primary")
    deliver("Before", "primary", "/primary")
    policy("backup")
    reload(401, None)
    reload(401, "wrong")
    active_policy("primary")
    deliver("Unauthorized", "primary", "/primary")
    next_probe = 0

    def signal_applied():
        nonlocal next_probe
        alive()
        if any(n.startswith("SignalProbe") and r == "backup" and p == "/backup"
               for n, r, p in sink.events):
            return True
        if time.monotonic() >= next_probe:
            request(base + "/api/v2/alerts", [firing(f"SignalProbe{time.monotonic_ns()}")])
            next_probe = time.monotonic() + 2
        return False

    proc.send_signal(signal.SIGHUP)
    wait(signal_applied, "SIGHUP routing change")
    active_policy("backup")
    assert status() == (started, "backup")
    deliver("AfterSignal", "backup", "/backup")

    receivers("/updated")
    reload(200)
    deliver("AfterPost", "backup", "/updated")

    policy("missing")
    receivers("/rejected")
    reload(500)
    active_policy("backup")
    assert status() == (started, "backup")
    deliver("InvalidRollback", "backup", "/updated")

    policy("primary")
    with socket.socket() as other:
        other.bind((HOST, 0))
        alternate = f"{HOST}:{other.getsockname()[1]}"
    configure(alternate)
    reload(500)
    deliver("RestartRequired", "backup", "/updated")

    configure(address)
    reload(200)
    deliver("Recovered", "primary", "/primary")
    print(f"SQLite PID {proc.pid}: SIGHUP, authenticated reload, webhook changes and rollback passed")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory, ExitStack() as stack:
        exercise(stack, Path(directory))
