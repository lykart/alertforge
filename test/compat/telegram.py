"""Verify incident delivery against a local Telegram API, including restart."""

import json
import shutil
import socket
import subprocess
import tempfile
from contextlib import ExitStack
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from queue import Queue
from threading import Thread
from urllib.error import URLError

from ha import AF, HOST, firing, request, stop, wait


class Telegram(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        if self.path != "/bot123:synthetic/sendMessage":
            return self.send_error(404)
        payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}')
        self.server.messages.put(payload)


def exercise(stack, work):
    sink = stack.enter_context(HTTPServer((HOST, 0), Telegram))
    sink.messages = Queue()
    thread = Thread(target=sink.serve_forever, daemon=True)
    thread.start()
    stack.callback(thread.join)
    stack.callback(sink.shutdown)
    with socket.socket() as sock:
        sock.bind((HOST, 0))
        address = f"{HOST}:{sock.getsockname()[1]}"
    base = f"http://{address}/monitor"
    examples = Path(__file__).resolve().parents[2] / "examples"
    shutil.copytree(examples / "notifications/templates", work / "templates")
    shutil.copyfile(examples / "rules/correlation-by-instance.yaml", work / "correlation.yaml")
    (work / "receivers.yaml").write_text(f"""route: {{receiver: demo}}
templates: ["templates/*.tmpl"]
receivers:
  - name: demo
    telegram_configs:
      - api_url: http://{HOST}:{sink.server_port}
        bot_token: "123:synthetic"
        chat_id: 1
        parse_mode: HTML
        send_resolved: true
        message: '{{{{ template "demo.incident" . }}}}'
""")
    (work / "routes.yaml").write_text("""apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: incidents
    target: incident
    match: 'true'
    receiver: demo
    group_by: [environment, instance]
    group_wait: 0s
    group_interval: 1s
    repeat_interval: 1h
""")
    (work / "alertforge.yaml").write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{address}", route_prefix: /monitor}}
auth: {{default: {{type: none}}}}
storage:
  state: {{driver: sqlite, path: state.db}}
incidents:
  policy_file: correlation.yaml
  min_members: 2
  stable_for: 3s
notifications:
  mode: live
  policy_file: routes.yaml
  receivers_file: receivers.yaml
  external_url: {base}
""")

    def launch():
        proc = subprocess.Popen([AF, "serve"], cwd=work)
        stack.callback(stop, proc)

        def ready():
            if proc.poll() is not None:
                raise RuntimeError("AlertForge exited")
            try:
                request(base + "/readyz")
                return True
            except URLError:
                return False

        wait(ready, "AlertForge startup")
        return proc

    proc = launch()
    alerts = [firing("HighLatency"), firing("QueueBacklog")]
    for alert in alerts:
        alert["labels"].update(environment="demo", instance="worker-1", cluster="east", severity="critical")
    alerts[0]["annotations"] = {"summary": "Latency > 2s", "description": "Check <upstream> & retries"}
    alerts[1]["annotations"] = {"description": "Queue depth high"}
    request(base + "/api/v2/alerts", alerts)
    for state in ("active", "resolved"):
        message = sink.messages.get(timeout=30)
        text = message["text"]
        assert message["parse_mode"] == "HTML" and len(text) < 4096, message
        assert "<b>Alerts:</b> 2" in text and "<b>Duration:</b>" in text, text
        assert ("Active incident" if state == "active" else "Incident resolved") in text, text
        if state == "resolved":
            assert "<b>Duration:</b> 0s" not in text, text
        assert all(part in text for part in ("worker-1", "critical", "HighLatency", "QueueBacklog",
                                             "Latency &gt; 2s", "&lt;upstream&gt; &amp; retries", "Queue depth high")), text
        if state == "active":
            incident_id = json.loads(request(base + "/api/v1/incidents"))["data"][0]["incident"]["id"]
        assert f'href="{base}/ui/incidents/{incident_id}"' in text, text
        history = json.loads(request(base + "/api/v1/incidents/" + incident_id))["data"]
        assert history[0]["incident"]["state"] == state
        if state == "active":
            wait(lambda: json.loads(request(base + "/api/v1/notifications"))["data"][0]["status"] == "delivered",
                 "firing delivery receipt")
            stop(proc)
            launch()
            for alert in alerts:
                alert["endsAt"] = datetime.now(timezone.utc).isoformat()
                alert.pop("annotations")
            request(base + "/api/v2/alerts", alerts)
    assert any(row["incident"]["state"] == "recovering" for row in history)
    jobs = json.loads(request(base + "/api/v1/notifications"))["data"]
    assert [job["action"] for job in jobs] == ["resolved", "open"]
    print("Telegram opening, silent recovery and resolution after restart OK")


if __name__ == "__main__":
    with ExitStack() as stack:
        exercise(stack, Path(stack.enter_context(tempfile.TemporaryDirectory())))
