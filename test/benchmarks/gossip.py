"""Run from the repository root with local Docker: python3 test/benchmarks/gossip.py."""

import argparse
import base64
import io
import json
import os
import secrets
import subprocess
import tarfile
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from datetime import datetime, timedelta, timezone
from pathlib import Path

AM = "prom/alertmanager:v0.35.1"
HELPER = "python:3.13-alpine"
COUNT = 1000
WINDOW = 60
INTERVAL = 15
GROUP = """group_by: [alertname]
group_wait: 30s
group_interval: 5m
repeat_interval: 4h"""
RECEIVERS = "route:\n  receiver: sink\n  " + GROUP.replace("\n", "\n  ") + """
receivers:
  - name: sink
"""
POLICY = """apiVersion: alertforge.io/v1alpha1
kind: RoutingPolicy
routes:
  - name: sink
    target: alert
    match: 'true'
    receiver: sink
    """ + GROUP.replace("\n", "\n    ") + "\n"

# Each helper owns one Docker network namespace. Only the server uses eth0.
CLIENT = """
import json, sys
from datetime import datetime
from urllib.request import Request, urlopen

def api(path, body=None):
    req = Request('http://127.0.0.1:9093/' + path, body, {'Content-Type': 'application/json'})
    with urlopen(req, timeout=20) as r:
        return r.read()

action, arg = sys.argv[1:]
if action == 'post':
    api('api/v2/alerts', sys.stdin.buffer.read())
    print('true')
elif action == 'ready':
    api(arg)
    cluster = json.loads(api('api/v2/status'))['cluster']
    print(json.dumps(cluster['status'] == 'ready' and len(cluster['peers']) == 3))
else:
    rows = json.loads(api('api/v2/alerts'))
    active = [r for r in rows if r['status']['state'] == 'active']
    current = sum(datetime.fromisoformat(r['endsAt']) == datetime.fromisoformat(arg)
                  for r in active)
    print(json.dumps([len(active), current]))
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


def cluster(stack, image):
    network = "gossip-" + secrets.token_hex(6)
    docker("network", "create", "--internal", network)
    stack.callback(docker, "network", "rm", network)
    helpers = []
    addresses = []
    for _ in range(3):
        helper = docker("run", "-d", "--network", network, HELPER, "sleep", "1800")
        stack.callback(docker, "rm", "-fv", helper)
        helpers.append(helper)
        ip = docker("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", helper)
        addresses.append(ip + ":9094")
    key = base64.b64encode(os.urandom(32)).decode()
    for i, helper in enumerate(helpers):
        peers = [a for a in addresses if a != addresses[i]]
        if image == AM:
            args = ["--config.file=/sink.yaml", "--storage.path=/alertmanager",
                    "--cluster.listen-address=:9094", "--cluster.advertise-address=" + addresses[i],
                    "--cluster.peer-timeout=2s", "--cluster.settle-timeout=5s"]
            if i:
                args.append("--cluster.peer=" + addresses[0])
            files = {"sink.yaml": RECEIVERS}
        else:
            args = ["serve", "--config", "/bench.yaml"]
            files = {"key": key, "routes.yaml": POLICY, "bench.yaml": f"""apiVersion: alertforge.io/v1alpha1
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
  bind: "{addresses[i]}"
  peers: {json.dumps(peers)}
  key_file: /key
  peer_timeout: 2s
notifications:
  mode: shadow
  policy_file: /routes.yaml
"""}
        node = docker("create", "--network", "container:" + helper, "--cpus=1", "--memory=768m",
                      "--tmpfs", "/tmp:rw,noexec,nosuid,size=64m,mode=1777",
                      "-e", "GOMAXPROCS=1", image, *args)
        stack.callback(docker, "rm", "-fv", node)
        configure(node, files)
        docker("start", node)
        time.sleep(0.3)
        if docker("inspect", "-f", "{{.State.Running}}", node) != "true":
            raise RuntimeError(subprocess.check_output(["docker", "logs", "--tail", "3", node],
                                                       stderr=subprocess.STDOUT).decode())
    return helpers


def counters(helper):
    path = "/sys/class/net/eth0/statistics/"
    return list(map(int, docker("exec", helper, "cat", path + "rx_bytes", path + "tx_bytes").split()))


def measure(pool, helpers, workload):
    before = list(pool.map(counters, helpers))
    start = time.monotonic()
    if workload:
        for offset in range(0, WINDOW, INTERVAL):
            time.sleep(max(0, start + offset - time.monotonic()))
            workload()
    time.sleep(max(0, start + WINDOW - time.monotonic()))
    after = list(pool.map(counters, helpers))
    elapsed = time.monotonic() - start
    result = {"seconds": round(elapsed, 3)}
    for i, name in enumerate(("rx", "tx")):
        values = [b[i] - a[i] for a, b in zip(before, after)]
        if min(values) < 0:
            raise RuntimeError("Counter reset")
        result[name + "_bytes_per_node"] = values
        result[name + "_bytes"] = sum(values)
        result[name + "_bytes_per_second"] = round(sum(values) / elapsed, 2)
    return result


def run(image, fanout):
    with ExitStack() as stack:
        helpers = cluster(stack, image)
        pool = stack.enter_context(ThreadPoolExecutor(3))

        def call(action, arg="", body=None):
            targets = helpers[:fanout] if action == "post" else helpers
            def invoke(helper):
                try:
                    return json.loads(docker("exec", "-i", helper, "python", "-c", CLIENT, action, arg, data=body))
                except subprocess.CalledProcessError as exc:
                    if action == "ready":
                        return False
                    raise RuntimeError(exc.stderr.decode().splitlines()[-1]) from None
            return list(pool.map(invoke, targets))

        def wait(action, arg, expected):
            deadline = time.monotonic() + 60
            while True:
                values = call(action, arg)
                if values == [expected] * 3:
                    return values
                if time.monotonic() > deadline:
                    raise TimeoutError((action, values))
                time.sleep(0.5)

        ready = "-/ready" if image == AM else "readyz"
        wait("ready", ready, True)
        now = datetime.now(timezone.utc).replace(microsecond=0)
        alerts = [{"labels": {"alertname": "HighLoad", "instance": f"node-{i}", "severity": "warning"},
                   "annotations": {"summary": "Synthetic high load"},
                   "startsAt": (now - timedelta(seconds=5)).isoformat()} for i in range(COUNT)]

        def send():
            end = (datetime.now(timezone.utc) + timedelta(minutes=10)).replace(microsecond=0).isoformat()
            for alert in alerts:
                alert["endsAt"] = end
            call("post", body=json.dumps(alerts, separators=(",", ":")).encode())
            return end

        started = time.monotonic()
        initial = wait("active", send(), [COUNT, COUNT])
        result = {"ingress_nodes": fanout, "initial_active": [a for a, _ in initial],
                  "initial_post_to_verified_seconds": round(time.monotonic() - started, 3)}
        time.sleep(35)
        result["idle"] = measure(pool, helpers, None)
        refreshes = []

        def heartbeat():
            started = time.monotonic()
            counts = wait("active", send(), [COUNT, COUNT])
            elapsed = time.monotonic() - started
            if elapsed >= INTERVAL:
                raise TimeoutError("Heartbeat exceeded interval")
            refreshes.append({"active_with_new_deadline": [n for _, n in counts],
                              "post_to_verified_seconds": round(elapsed, 3)})

        result["heartbeat"] = measure(pool, helpers, heartbeat)
        result["refreshes"] = refreshes
        wait("ready", ready, True)
        return result


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--revision", default="2db03ef8daf9")
    parser.add_argument("--output", type=Path, default=Path(__file__).parent / "results" / "gossip.json")
    parser.add_argument("--af-only", action="store_true")
    args = parser.parse_args()
    endpoint = os.getenv("DOCKER_HOST") or docker("context", "inspect", "-f", "{{.Endpoints.docker.Host}}")
    if not endpoint.startswith("unix://"):
        raise RuntimeError("Local Docker required")
    revision = subprocess.check_output(["git", "rev-parse", "--verify", "--end-of-options",
                                        args.revision + "^{commit}"], text=True).strip()
    image = "alertforge:gossip-" + secrets.token_hex(6)
    configs = subprocess.check_output(["git", "ls-tree", "-r", "--name-only", revision, "--",
                                       "deploy/compose/configs/container.yaml", "configs/container.yaml"],
                                      text=True).splitlines()
    source = subprocess.check_output(["git", "archive", revision, "Dockerfile", ".dockerignore",
                                      "backend", "frontend", *configs])
    docker("build", "-q", "-t", image, "-", data=source)
    with ExitStack() as stack:
        stack.callback(docker, "image", "rm", image)
        if docker("run", "--rm", "--network", "none", image, "version") != "alertforge dev":
            raise RuntimeError("Unexpected build version")
        report = {"alertforge_revision": revision[:7], "alertmanager": AM, "alerts": COUNT,
                  "nodes": 3, "interval_seconds": INTERVAL, "window_seconds": WINDOW,
                  "node_limits": "1 CPU, GOMAXPROCS=1, 768 MiB RAM, 64 MiB temporary filesystem",
                  "sink": "sink, no integrations; AlertForge shadow mode",
                  "scope": "Docker eth0 per node; loopback API excluded. TX and RX count opposite ends.",
                  "idle": "Active alerts, 35s after initial verification, no writes",
                  "heartbeat": "One batch per ingress per interval, extending endsAt; includes idle traffic",
                  "timing": "Wall time includes docker exec, client startup, polling and all-node verification"}
        for name, target, fanout in [("alertmanager_fanout", AM, 3), ("alertforge_fanout", image, 3),
                                      ("alertforge_single_ingress", image, 1)]:
            if args.af_only and target == AM:
                continue
            print(name, flush=True)
            report[name] = run(target, fanout)
            print(report[name], flush=True)
        output = args.output
        output.parent.mkdir(exist_ok=True)
        output.write_text(json.dumps(report, indent=2) + "\n")


if __name__ == "__main__":
    main()
