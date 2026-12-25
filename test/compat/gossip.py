"""Exercise autonomous SQLite replicas, a real webhook and a stale returning peer."""

import base64
import json
import os
import signal
import socket
import sqlite3
import subprocess
import tempfile
import time
from contextlib import ExitStack, closing
from datetime import datetime, timedelta, timezone
from http.server import HTTPServer
from pathlib import Path
from threading import Thread
from urllib.error import URLError
from urllib.request import Request, urlopen

from ha import AF, HOST, Sink, firing, policies, request, stop, wait


def addresses():
    with ExitStack() as sockets:
        result = []
        for i in range(6):
            tcp = sockets.enter_context(socket.socket())
            tcp.bind((HOST, 0))
            if i >= 3:
                udp = sockets.enter_context(socket.socket(socket.AF_INET, socket.SOCK_DGRAM))
                udp.bind(tcp.getsockname())
            result.append(f"{HOST}:{tcp.getsockname()[1]}")
        return result[:3], result[3:]


def exercise(stack, work):
    sink = stack.enter_context(HTTPServer((HOST, 0), Sink))
    sink.events = []
    thread = Thread(target=sink.serve_forever, daemon=True)
    thread.start()
    stack.callback(thread.join)
    stack.callback(sink.shutdown)
    policies(work, sink)
    (work / "correlation.yaml").write_bytes(
        (Path(__file__).resolve().parents[2] / "examples/rules/correlation.yaml").read_bytes())
    (work / "key").write_bytes(base64.b64encode(os.urandom(32)))
    http, mesh = addresses()
    procs = {}

    def api(i, path, body=None):
        return request("http://" + http[i] + "/api/v2/" + path, body)

    def launch(i):
        config = work / f"node{i}.yaml"
        config.write_text(f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: "{http[i]}"}}
auth:
  ingest: {{type: none, source_id: synthetic}}
  api: {{type: none}}
  silences: {{type: none}}
storage:
  state: {{driver: sqlite, path: node{i}.db}}
cluster:
  mode: gossip
  name: synthetic
  node: node-{i}
  bind: "{mesh[i]}"
  advertise: "{mesh[i]}"
  peers: {json.dumps([address for address in mesh if address != mesh[i]])}
  key_file: key
  peer_timeout: 2s
incidents:
  policy_file: correlation.yaml
  min_members: 1
notifications:
  mode: live
  policy_file: routes.yaml
  receivers_file: receivers.yaml
  external_url: http://{http[i]}
""")
        proc = subprocess.Popen([AF, "serve", "--config", config], cwd=work)
        procs[i] = proc
        stack.callback(stop, proc)

        def ready():
            if proc.poll() is not None:
                raise RuntimeError(f"node {i} exited")
            try:
                request("http://" + http[i] + "/readyz")
                return True
            except URLError:
                return False

        wait(ready, f"node {i} readiness")

    def joined(nodes):
        for i in nodes:
            cluster = json.loads(api(i, "status"))["cluster"]
            if cluster["status"] != "ready" or {p["name"] for p in cluster["peers"]} != {
                f"node-{j}" for j in nodes
            }:
                return False
        return True

    def receipted(i, minimum=1):
        with closing(sqlite3.connect(work / f"node{i}.db")) as db:
            row = db.execute("SELECT snapshot FROM adapter_checkpoints WHERE adapter='gossip:synthetic'").fetchone()
            return bool(row and len(json.loads(row[0])) >= minimum)

    def counts():
        return [(event["alerts"][0]["labels"]["alertname"], event["status"]) for _, event in sink.events]

    def incidents(i, name, state):
        data = json.loads(request("http://" + http[i] + "/api/v1/incidents?limit=20"))["data"]
        return [r["incident"]["id"] for r in data if r["incident"]["state"] == state
                and r["incident"]["labels"].get("alertname") == name]

    def converged_incident(name):
        ids = [incidents(i, name, "active") for i in range(3)]
        return len(ids[0]) == 1 and ids[0] == ids[1] == ids[2]

    for i in range(3):
        launch(i)
    wait(lambda: joined(range(3)), "initial membership")
    muted = firing("Muted")
    silence = dict(matchers=[dict(name="alertname", value="Muted", isRegex=False)],
                   startsAt=muted["startsAt"], endsAt=muted["endsAt"], createdBy="test", comment="synthetic")
    sid = json.loads(api(2, "silences", silence))["silenceID"]
    wait(lambda: all(any(s["id"] == sid for s in json.loads(api(i, "silences"))) for i in range(3)),
         "silence propagation")
    before = firing("Before")
    api(1, "alerts", [before, muted])
    wait(lambda: all(len(json.loads(api(i, "alerts"))) == 2 for i in range(3)), "single-writer fan-out")
    for i in range(3):
        rows = json.loads(api(i, "alerts?filter=alertname%3DMuted"))
        assert rows[0]["status"]["silencedBy"] == [sid]
    wait(lambda: all(receipted(i) for i in range(3)), "durable delivery receipts")
    wait(lambda: counts(), "first webhook")
    time.sleep(5)
    assert counts() == [("Before", "firing")], counts()
    wait(lambda: converged_incident("Before"), "common active incident ID")
    iid, = incidents(0, "Before", "active")
    before["endsAt"] = (datetime.now(timezone.utc) + timedelta(hours=1)).isoformat()
    api(2, "alerts", [before])
    deadline = datetime.fromisoformat(before["endsAt"])
    wait(lambda: all(datetime.fromisoformat(json.loads(api(i, "alerts?filter=alertname%3DBefore"))[0]["endsAt"]
                                            .replace("Z", "+00:00")) == deadline for i in range(3)), "heartbeat")
    before["endsAt"] = datetime.now(timezone.utc).isoformat()
    api(0, "alerts", [before])
    wait(lambda: all(not json.loads(api(i, "alerts?filter=alertname%3DBefore")) for i in range(3)),
         "cross-node resolution")
    wait(lambda: all(iid in incidents(i, "Before", "resolved") and not incidents(i, "Before", "active")
                     for i in range(3)), "incident recovery")
    wait(lambda: ("Before", "resolved") in counts(), "resolved webhook")
    wait(lambda: all(receipted(i, 2) for i in range(3)), "replicated resolution acknowledgement")
    print("Gossip: open, renew and resolve on three different nodes; incident ID and recovery converged")
    sender = http.index(sink.events[0][1]["externalURL"].rstrip("/").removeprefix("http://"))
    stop(procs[sender])
    a, b = [i for i in range(3) if i != sender]
    after = firing("After")
    api(b, "alerts", [after])
    wait(lambda: joined([a, b]), "loss of first sender")
    wait(lambda: ("After", "firing") in counts(), "surviving sender")
    procs[b].send_signal(signal.SIGSTOP)
    wait(lambda: joined([a]), "single remaining node")
    with urlopen(Request(f"http://{http[a]}/api/v2/silence/{sid}", method="DELETE"), timeout=3) as r:
        assert r.status == 200
    wait(lambda: ("Muted", "firing") in counts(), "autonomous delivery without quorum")
    procs[b].send_signal(signal.SIGCONT)
    launch(sender)
    wait(lambda: joined(range(3)), "rejoin")
    wait(lambda: all(json.loads(api(i, "alerts?filter=alertname%3DAfter")) for i in range(3)),
         "missed active alert on restart")
    wait(lambda: converged_incident("After"), "rejoined incident")
    wait(lambda: all(json.loads(api(i, "silence/" + sid))["status"]["state"] == "expired"
                     for i in range(3)), "expired silence on stale nodes")
    time.sleep(6)
    assert counts() == [("Before", "firing"), ("Before", "resolved"),
                        ("After", "firing"), ("Muted", "firing")], counts()
    print("Gossip: three SQLite replicas, receipt persistence, SIGKILL, isolated delivery, rejoin and expiry OK")


if __name__ == "__main__":
    with ExitStack() as resources:
        exercise(resources, Path(resources.enter_context(tempfile.TemporaryDirectory())))
