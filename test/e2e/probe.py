import json
import sys
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from urllib.request import Request, urlopen


SOURCES = ("prometheus", "vmalert")
LABELS = {"alertname": "SyntheticFiring"}
IDS = Path("/tmp/ids.json")


class Receiver(BaseHTTPRequestHandler):
    def log_request(self, code="-", size="-"):
        pass

    def do_POST(self):
        if self.path in ("/notify", "/bot123:synthetic/sendMessage"):
            payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            if self.path == "/notify":
                if payload["version"] != "4" or not payload["alerts"]:
                    return self.send_error(400)
                channel, status = "webhook", payload["status"]
            else:
                channel, status = "telegram", payload["text"].split(":")[0]
            if status not in ("firing", "resolved"):
                return self.send_error(400)
            with Path("/tmp", channel).open("a") as out:
                out.write(status + "\n")
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"ok":true,"result":{"message_id":1,"chat":{"id":1}}}')
            return
        source = self.path.split("/")[1]
        if source not in SOURCES or self.path != f"/{source}/api/v2/alerts":
            return self.send_error(404)
        batch = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if len(batch) != 1 or batch[0]["labels"] != LABELS or "Authorization" in self.headers:
            return self.send_error(400)
        with Path("/tmp", source).open("a") as out:
            out.write("1")
        self.send_response(204)
        self.end_headers()


def counts():
    return {s: Path("/tmp", s).stat().st_size for s in SOURCES}


def wait_for(check):
    deadline = time.monotonic() + 60
    while True:
        try:
            return check()
        except (OSError, AssertionError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.5)


def read(route):
    token = Path("/run/secrets/reader").read_text()
    request = Request("http://alertforge:9093/api/v1/" + route,
                      headers={"Authorization": "Bearer " + token})
    with urlopen(request, timeout=3) as response:
        page = json.load(response)
    assert not page.get("nextCursor"), route
    return page["data"]


def snapshot():
    sources = read("sources")
    seen = {s["id"]: datetime.fromisoformat(s["lastSeenAt"]) for s in sources}
    assert seen.keys() == set(SOURCES), sources
    assert all(s["active"] == s["total"] == 1 for s in sources), sources
    alerts = read("alerts")
    ids = {a["sourceId"]: a["id"] for a in alerts}
    assert len(alerts) == len(set(ids.values())) == 2 and ids.keys() == seen.keys(), alerts
    for alert in alerts:
        assert alert["labels"] == LABELS and alert["status"] == "firing", alert
        events = read(f"alerts/{alert['id']}/timeline")
        assert [e["kind"] for e in events] == ["opened"], events
    return seen, ids


def deliveries(before):
    now = counts()
    assert all(now[s] > before[s] for s in SOURCES), (before, now)
    return now


def api(host, route, batch=None):
    payload = json.dumps(batch).encode() if batch else None
    request = Request(f"http://{host}:9093/{route}", data=payload,
                      headers={"Content-Type": "application/json", "X-AlertForge-Write": "1"})
    with urlopen(request, timeout=4) as response:
        if batch and route == "api/v2/alerts":
            assert response.status == 204
        elif route.startswith("api/"):
            return json.load(response)
        else:
            return response.read().decode()


def notifications(expected):
    jobs = api("hybrid", "api/v1/notifications?status=delivered")["data"]
    assert len(jobs) == 2 * len(expected)
    for channel in ("webhook", "telegram"):
        assert Path("/tmp", channel).read_text().splitlines() == expected
        assert sum(job["integration"] == channel + "/0" for job in jobs) == len(expected)
    assert all(job["mode"] == "live" and "payload" not in job and "destination" not in job for job in jobs)
    print("History offline, webhook and Telegram:", expected)


def offline():
    for host in ("pressure", "hybrid"):
        wait_for(lambda: api(host, "readyz"))
    api("pressure", "api/v2/alerts", [{"labels": {"alertname": "LowSpace"}}])
    page = api("pressure", "api/v1/sources")
    assert page["data"][0]["active"] == 1
    assert page["history"]["dropped"] == 1 and page["history"]["pendingBytes"] == 0
    assert page["history"]["firstGapAt"] == page["history"]["lastGapAt"]
    print("12 MiB filesystem: state committed, gap recorded")
    now = datetime.now(timezone.utc)
    deadline = now + timedelta(seconds=8)
    Path("/tmp/deadline").write_text(deadline.isoformat())
    item = {"labels": {"alertname": "LeaseBoundary"},
            "startsAt": (now - timedelta(seconds=1)).isoformat(), "endsAt": deadline.isoformat()}
    silence = api("hybrid", "api/v1/silences", {
        "matchers": [{"name": "alertname", "op": "=", "value": "LeaseBoundary"}],
        "startsAt": item["startsAt"], "endsAt": item["endsAt"], "comment": "maintenance"})
    api("hybrid", "api/v2/alerts", [item, item])
    page = api("hybrid", "api/v1/sources")
    assert not page["history"]["available"] and page["history"]["pendingBytes"] > 0
    assert page["data"][0]["active"] == 1
    muted = api("hybrid", "api/v1/suppression")["muted"]
    assert list(muted.values()) == [["silence:" + silence["id"]]]
    assert not api("hybrid", "api/v1/notifications")["data"]
    expired = api("hybrid", "api/v1/silences/" + silence["id"] + "/expire", {"revision": 1})
    assert expired["status"] == "expired" and expired["revision"] == 2
    print("Suppression kept the alert visible and blocked both integrations")
    wait_for(lambda: notifications(["firing"]))
    assert datetime.now(timezone.utc) < deadline


def expired():
    api("hybrid", "readyz")
    system = api("hybrid", "api/v1/system")
    assert system["ready"] and system["split"] and not system["history"]["available"]
    assert system["exportLagSeconds"] > 0 and "historyBytes" not in system
    page = api("hybrid", "api/v1/sources")
    assert not page["history"]["available"] and page["history"]["pendingBytes"] > 0
    assert page["data"][0]["active"] == 0 and page["data"][0]["total"] == 1
    notifications(["firing", "resolved"])
    print("History offline: expired lease recovered after restart")


def exported():
    page = api("hybrid", "api/v1/alerts")
    assert page["history"] == {"available": True, "pendingBytes": 0, "dropped": 0}
    system = api("hybrid", "api/v1/system")
    assert system["historyBytes"] > 0 and system["stateBytes"] > 0
    assert system["exportLagSeconds"] == 0 and system["history"]["available"]
    assert len(page["data"]) == 1
    alert = page["data"][0]
    deadline = datetime.fromisoformat(Path("/tmp/deadline").read_text())
    assert alert["status"] == "expired" and datetime.fromisoformat(alert["endsAt"]) == deadline
    events = api("hybrid", f"api/v1/alerts/{alert['id']}/timeline")["data"]
    assert [e["kind"] for e in events] == ["opened", "expired"], events
    metrics = api("hybrid", "metrics")
    for role in ("state", "history"):
        assert f'alertforge_storage_database_size_bytes{{role="{role}"}}' in metrics
    assert "alertforge_history_export_lag_seconds 0\n" in metrics
    print("History recovered: one opening, one expiry at the original deadline")


def check(phase):
    if phase == "offline":
        return offline()
    if phase == "deadline":
        deadline = datetime.fromisoformat(Path("/tmp/deadline").read_text())
        time.sleep(max(0, deadline.timestamp() - time.time()))
        return
    if phase == "expired":
        return wait_for(expired)
    if phase == "export":
        return wait_for(exported)
    if phase == "outage":
        before = counts()
        after = wait_for(lambda: deliveries(before))
        print("AlertForge stopped, receiver:", before, "->", after)
        return

    before, ids = wait_for(snapshot)
    if phase == "resends":
        IDS.write_text(json.dumps(ids))
    else:
        assert ids == json.loads(IDS.read_text()), ids

    def renewed():
        now, current = snapshot()
        assert current == ids and all(now[s] > before[s] for s in SOURCES), (before, now, current)
        return now

    after = wait_for(renewed)
    received = wait_for(lambda: deliveries(dict.fromkeys(SOURCES, 0)))
    print(phase, "one opening each:", ids, "receiver:", received)
    for source in SOURCES:
        print(source, before[source].isoformat(), "->", after[source].isoformat())


if __name__ == "__main__":
    if sys.argv[1] == "serve":
        HTTPServer(("", 8080), Receiver).serve_forever()
    else:
        check(sys.argv[1])
