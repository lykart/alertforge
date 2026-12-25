"""Run with python3 test/compat/partition.py [IMAGE]. Requires local Docker images."""

import argparse
import base64
import io
import json
import os
import secrets
import subprocess
import tarfile
import tempfile
import time
from collections import Counter
from contextlib import ExitStack
from pathlib import Path
from types import SimpleNamespace

from ha import WINDOW, firing, policies, wait

HELPER = "python:3.13-alpine"
NODES = range(3)
SINK = """
import json
from http.server import HTTPServer
from ha import Sink

class Recorder(Sink):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps(self.server.events).encode())

server = HTTPServer(("127.0.0.1", 9095), Recorder)
server.events = []
server.serve_forever()
"""
CLIENT = """
import sys
from ha import request
import json
path, body = sys.argv[1:]
url = "9095/" if path == "events" else "9093/api/v2/" + path
print(request("http://127.0.0.1:" + url, json.loads(body)).decode() or "null")
"""


def docker(*args, data=None):
    return subprocess.check_output(["docker", *args], input=data, stderr=subprocess.PIPE).decode().strip()


def configure(node, files):
    stream = io.BytesIO()
    with tarfile.open(fileobj=stream, mode="w") as archive:
        for name, value in files.items():
            content = value.encode()
            info = tarfile.TarInfo(name)
            info.size = len(content)
            info.uid, info.mode = 65532, 0o400 if name == "key" else 0o444
            archive.addfile(info, io.BytesIO(content))
    docker("cp", "-a", "-", node + ":/", data=stream.getvalue())


def exercise(stack, image, peer_timeout):
    network = "partition-" + secrets.token_hex(6)
    prefix = f"10.{secrets.randbelow(256)}.{secrets.randbelow(256)}"
    docker("network", "create", "--internal", "--subnet", prefix + ".0/28", network)
    stack.callback(docker, "network", "rm", network)
    ips = [f"{prefix}.{i + 2}" for i in NODES]
    helpers = []
    work = Path(stack.enter_context(tempfile.TemporaryDirectory()))
    policies(work, SimpleNamespace(server_port=9095))
    files = {p.name: p.read_text() for p in work.glob("*.yaml")}
    files["key"] = base64.b64encode(os.urandom(32)).decode()
    for i in NODES:
        helper = docker("run", "--pull=never", "-d", "--network", network, "--ip", ips[i],
                        "-v", f"{Path(__file__).with_name('ha.py').resolve()}:/test/compat/ha.py:ro",
                        "-w", "/test/compat", HELPER, "python", "-c", SINK)
        stack.callback(docker, "rm", "-fv", helper)
        helpers.append(helper)
        node = docker("create", "--pull=never", "--network", "container:" + helper,
                      image, "serve", "--config", "/node.yaml")
        stack.callback(docker, "rm", "-fv", node)
        files["node.yaml"] = f"""apiVersion: alertforge.io/v1alpha1
kind: Configuration
server: {{listen: ":9093"}}
auth:
  ingest: {{type: none, source_id: synthetic}}
  api: {{type: none}}
  silences: {{type: none}}
storage:
  state: {{driver: sqlite, path: /data/state.db}}
cluster:
  mode: gossip
  name: synthetic
  node: node-{i}
  bind: "{ips[i]}:9094"
  peers: {json.dumps([ip + ":9094" for ip in ips if ip != ips[i]])}
  key_file: /key
  peer_timeout: {peer_timeout}s
notifications:
  mode: live
  policy_file: /routes.yaml
  receivers_file: /receivers.yaml
  external_url: http://node-{i}:9093
"""
        configure(node, files)
        docker("start", node)

    def api(i, path, body=None):
        return json.loads(docker("exec", helpers[i], "python", "-c", CLIENT, path, json.dumps(body)))

    def membership(*groups):
        for group in groups:
            for i in group:
                cluster = api(i, "status")["cluster"]
                if cluster["status"] != "ready" or {p["name"] for p in cluster["peers"]} != {
                    f"node-{j}" for j in group
                }:
                    return False
        return True

    def active(i):
        return {a["labels"]["alertname"] for a in api(i, "alerts")}

    def report(phase, expected):
        samples = [[(a["labels"]["alertname"], at) for at, e in api(i, "events")
                    for a in e["alerts"] if a["status"] == "firing"] for i in NODES]
        events = [[name for name, _ in rows] for rows in samples]
        counts = Counter(name for names in events for name in names)
        missing = sorted(expected - counts.keys())
        print(f"{phase}: firing by sender={events}, duplicates={sum(counts.values()) - len(counts)}, "
              f"missing={missing}", flush=True)
        wanted = Counter(expected)
        if "Shared" in expected:
            wanted["Shared"] += 1
        if counts != wanted:
            first = min(at for rows in samples for _, at in rows)
            print("Webhook seconds from first delivery:", [[(name, round(at-first, 3)) for name, at in rows]
                                                          for rows in samples])
            raise RuntimeError(f"Unexpected delivery: {counts}")
        return events

    def round_robin(phase):
        names = [phase + str(i) for i in NODES]
        for i, name in enumerate(names):
            api(i, "alerts", [firing(name)])
        return set(names)

    wait(lambda: membership(NODES), "initial membership")
    expected = round_robin("Before")
    wait(lambda: all(active(i) == expected for i in NODES), "initial fan-out")
    time.sleep(max(WINDOW, 2*peer_timeout+3))
    report("joined", expected)

    docker("network", "disconnect", network, helpers[2])
    wait(lambda: membership([0, 1], [2]), "2+1 partition")
    muted = firing("Muted")
    silence = dict(matchers=[dict(name="alertname", value="Muted", isRegex=False)],
                   startsAt=muted["startsAt"], endsAt=muted["endsAt"], createdBy="test", comment="synthetic")
    sid = api(2, "silences", silence)["silenceID"]
    expected.update(round_robin("Split"))
    shared = firing("Shared")
    api(0, "alerts", [shared])
    api(2, "alerts", [shared, muted])
    expected.add("Shared")
    time.sleep(max(WINDOW, 2*peer_timeout+3))
    events = report("2+1", expected)
    if not {"Shared", "Split2"} <= set(events[2]) or not {"Shared", "Split0", "Split1"} <= set(events[0] + events[1]):
        raise RuntimeError("Both partitions must deliver independently")
    if any("Split2" in active(i) or api(i, "silences") for i in (0, 1)) or active(2) & {"Split0", "Split1"}:
        raise RuntimeError("State crossed partition")

    start = time.monotonic()
    docker("network", "connect", "--ip", ips[2], network, helpers[2])
    wait(lambda: membership(NODES), "rejoin")
    print(f"Membership restored in {time.monotonic() - start:.2f}s")

    def converged(i):
        rows = api(i, "alerts")
        return ({a["labels"]["alertname"] for a in rows} == expected | {"Muted"}
                and any(a["labels"]["alertname"] == "Muted" and a["status"]["silencedBy"] == [sid]
                        for a in rows))

    wait(lambda: all(converged(i) for i in NODES), "alert and silence convergence")
    print(f"Alerts and silence observed on all nodes in {time.monotonic() - start:.2f}s")
    expected.update(round_robin("After"))
    wait(lambda: all(converged(i) for i in NODES), "post-heal fan-out")
    time.sleep(max(WINDOW, 2*peer_timeout+3))
    report("healed", expected)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image", nargs="?", default=os.getenv("AF_IMAGE", "alertforge:partition-test"))
    parser.add_argument("--peer-timeout", type=int, default=5, choices=range(1, 11))
    args = parser.parse_args()
    with ExitStack() as resources:
        exercise(resources, args.image, args.peer_timeout)
