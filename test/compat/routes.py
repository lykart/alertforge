"""Verify offline selection against amtool and an isolated Alertmanager."""

import hashlib
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import urllib.request


ROOT = Path(__file__).resolve().parent
CLI = Path("bin/alertforge").resolve()
VERSION = "v0.35.1"
AM = Path(os.environ["AM_BIN"]).resolve()
CASES = [
    ("fanout", {"severity": "critical", "team": "ops"}, ["audit", "oncall"]),
    ("inherited", {"team": "infra", "service": "api"}, ["platform"]),
    ("parent", {"team": "ops"}, ["platform"]),
    ("missing", {"severity": "warning"}, ["archive"]),
    ("anchored", {"team": "devops"}, ["fallback"]),
    ("continue", {"severity": "critical", "team": "qa"}, ["audit"]),
]


def assess_integrations(work):
    marker = "synthetic-binding"
    url = f"https://sink.invalid/{marker}"
    integrations = {
        "sns": {"topic_arn": "arn:aws:sns:us-east-1:000000000000:example"},
        "discord": {"webhook_url": url},
        "email": {"to": "ops@example.invalid", "from": "alerts@example.invalid",
                  "smarthost": "mail.example.invalid:587"},
        "incidentio": {"url": url, "alert_source_token": marker},
        "jira": {"api_url": url, "project": "ALERT", "issue_type": "Task"},
        "mattermost": {"webhook_url": url},
        "msteams": {"webhook_url": url},
        "msteamsv2": {"webhook_url": url},
        "opsgenie": {"api_key": marker},
        "pagerduty": {"routing_key": marker},
        "pushover": {"token": marker, "user_key": marker},
        "rocketchat": {"api_url": url, "token": marker, "token_id": marker, "channel": "ops"},
        "slack": {"api_url": url, "channel": "ops"},
        "victorops": {"api_key": marker, "routing_key": marker},
        "telegram": {"bot_token": marker, "chat_id": 42},
        "webex": {"room_id": "ops", "http_config": {"authorization": {"credentials": marker}}},
        "webhook": {"url": url},
        "wechat": {"api_secret": marker, "corp_id": marker, "agent_id": "42"},
    }
    receiver = {"name": "synthetic"}
    for key, fields in integrations.items():
        receiver[key + "_configs"] = [fields]
    source = Path(work) / "integrations.yml"
    source.write_text(json.dumps({"route": {"receiver": "synthetic"}, "receivers": [receiver]}))
    subprocess.run([AM / "amtool", "check-config", source], check=True)
    cmd = [CLI, "import-alertmanager", "--root", work, "--file", source.name,
           "--baseline", VERSION, "--amtool", AM / "amtool"]
    report = subprocess.check_output(cmd)
    text = subprocess.check_output(cmd + ["--format", "text"])
    result = json.loads(report)
    if marker.encode() in report + text or result["deployable"]:
        raise ValueError("unsafe assessment")
    for key in integrations:
        path = f"receivers[0].{key}_configs"
        if not any(d["source"] == path and d["outcome"] != "preserved" for d in result["diagnostics"]):
            raise ValueError(f"unreported integration: {key}")
    print(f"assessment-v1: {len(integrations)} integrations, redacted, no traffic")


def legacy_selection(work):
    source = Path(work) / "legacy.yml"
    source.write_text("""
route:
  receiver: fallback
  group_by: [alertname]
  routes:
    - receiver: ops
      match: {team: platform}
      match_re: {service: 'api|web'}
      matchers: ['severity!="debug"', 'env!~"dev|qa"']
receivers:
  - name: fallback
  - name: ops
templates: ['templates/*.tmpl']
""")
    templates = Path(work) / "templates"
    templates.mkdir()
    template = templates / "subject.tmpl"
    template.write_text('{{ define "synthetic.subject" }}Example{{ end }}')
    cmd = [CLI, "import-alertmanager", "--root", work, "--file", source.name,
           "--baseline", VERSION, "--amtool", AM / "amtool"]
    rules = Path(work) / "legacy.json"
    rules.write_text(json.dumps(json.loads(subprocess.check_output(cmd))["candidate"]))
    cases = []
    for name, changes, target in [
        ("included", {}, "ops"),
        ("debug", {"severity": "debug"}, "fallback"),
        ("excluded", {"env": "qa"}, "fallback"),
        ("prefix", {"service": "webhook"}, "fallback"),
    ]:
        labels = {"alertname": name, "team": "platform", "service": "web", **changes}
        subprocess.run([AM / "amtool", "config", "routes", "test",
                        f"--config.file={source}", f"--verify.receivers={target}",
                        *(f"{k}={v}" for k, v in labels.items())], check=True)
        cases.append(dict(name=name, labels=labels, receivers=[target], source="fixture",
                          status="firing", kind="opened", observedAt="2026-01-01T10:00:00Z"))
    fixtures = Path(work) / "legacy-tests.json"
    fixtures.write_text(json.dumps(dict(apiVersion="alertforge.io/v1alpha1",
                                        kind="RuleTests", cases=cases)))
    subprocess.run([CLI, "check-rules", "--rules", rules, "--fixtures", fixtures], check=True)
    template.unlink()
    rejected = subprocess.run(cmd, capture_output=True)
    if not rejected.returncode or json.loads(rejected.stdout)["candidate"] is not None:
        raise ValueError("unresolved template glob must block candidate generation")
    print("legacy-v1: matcher maps, negative matchers and template references verified")


def baseline(work, alerts):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        address = "127.0.0.1:%s" % sock.getsockname()[1]
    url = f"http://{address}"
    command = [
        AM / "alertmanager", "--cluster.listen-address=",
        f"--web.listen-address={address}", f"--storage.path={work}/state",
        f"--config.file={ROOT}/alertmanager.yml",
    ]
    with subprocess.Popen(command, stderr=subprocess.DEVNULL) as server:
        try:
            for _ in range(100):
                if server.poll() is not None:
                    raise RuntimeError("Alertmanager exited before readiness")
                try:
                    with urllib.request.urlopen(url + "/-/ready", timeout=1):
                        break
                except OSError:
                    time.sleep(0.05)
            else:
                raise TimeoutError("Alertmanager not ready")
            endpoint = url + "/api/v2/alerts"
            req = urllib.request.Request(endpoint, json.dumps(alerts).encode(),
                                         {"Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=5):
                pass
            with urllib.request.urlopen(endpoint, timeout=5) as response:
                return {a["labels"]["alertname"]: sorted(r["name"] for r in a["receivers"])
                        for a in json.load(response)}
        finally:
            server.terminate()


def main():
    for name in ("amtool", "alertmanager"):
        binary = AM / name
        version = subprocess.check_output([binary, "--version"], stderr=subprocess.STDOUT)
        if not version.startswith(f"{name}, version {VERSION[1:]} ".encode()):
            raise ValueError(f"expected {name} {VERSION}")
        print(name, "sha256", hashlib.sha256(binary.read_bytes()).hexdigest())
    with tempfile.TemporaryDirectory() as work:
        cases = []
        for name, labels, expected in CASES:
            labels = {"alertname": name, **labels}
            subprocess.run([AM / "amtool", "config", "routes", "test",
                            f"--config.file={ROOT}/alertmanager.yml",
                            "--verify.receivers=" + ",".join(expected),
                            *(f"{k}={v}" for k, v in labels.items())], check=True)
            cases.append(dict(name=name, labels=labels, receivers=expected, source="fixture",
                              status="firing", kind="opened", observedAt="2026-01-01T10:00:00Z"))
        actual = baseline(work, [{"labels": c["labels"]} for c in cases])
        if actual != {c["name"]: sorted(c["receivers"]) for c in cases}:
            raise ValueError(f"unexpected API receiver sets: {actual}")
        cmd = [CLI, "import-alertmanager", "--root", ROOT, "--file", "alertmanager.yml",
               "--baseline", VERSION, "--amtool", AM / "amtool", "--format", "json"]
        report = subprocess.check_output(cmd)
        if report != subprocess.check_output(cmd):
            raise ValueError("non-deterministic import")
        rules = Path(work) / "rules.json"
        fixtures = Path(work) / "fixtures.json"
        rules.write_text(json.dumps(json.loads(report)["candidate"]))
        fixtures.write_text(json.dumps(dict(apiVersion="alertforge.io/v1alpha1",
                                            kind="RuleTests", cases=cases)))
        subprocess.run([CLI, "check-rules", "--rules", rules, "--fixtures", fixtures], check=True)
        print("routes-v1: API receiver sets and ordered offline routes agree; delivery not tested")
        assess_integrations(work)
        legacy_selection(work)


if __name__ == "__main__":
    main()
