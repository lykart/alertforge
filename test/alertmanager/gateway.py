from datetime import datetime, timezone
from urllib.request import Request, urlopen

from probe import AF, AM, alert, api, batches, ready, resolve, stamp, wait


def subject(item, incident_id):
    labels = item["labels"]
    assert labels.get("alertforge_origin") == "alertforge", labels
    if "incident_id" in labels:
        assert labels["incident_id"] == incident_id, labels
        return labels["severity"]
    assert labels.get("alertforge_source") == "anonymous", labels
    assert labels["alertname"] == "Direct" and labels["instance"] == "visible", labels
    return "direct"


def published(incident_id, severity):
    items = api(AM, "/api/v2/alerts")
    leases = {subject(a, incident_id): datetime.fromisoformat(a["endsAt"]) for a in items}
    assert len(items) == 2 and set(leases) == {"direct", severity}, items
    assert all(0 < (end - datetime.now(timezone.utc)).total_seconds() <= 13 for end in leases.values()), leases
    return leases


def received(incident_id, **expected):
    history = {}
    for batch in batches():
        for item in batch["alerts"]:
            key = subject(item, incident_id)
            states = history.setdefault(key, [])
            if not states or states[-1] != item["status"]:
                states.append(item["status"])
    assert history == expected, history


def active_incident():
    rows = api(AF, "/api/v1/incidents?state=active")["data"]
    assert len(rows) == 1 and rows[0]["incident"]["severity"] == "warning", rows
    return rows[0]["incident"]["id"]


def no_loop():
    view = api(AF, "/api/v1/companion")
    assert view.get("lastWebhook") and view.get("lastSuccess") and view["ignored"] > 0, view
    assert not view["alerts"], view
    alerts = api(AF, "/api/v1/alerts")["data"]
    assert all(a["sourceId"] == "anonymous" for a in alerts), alerts


def main():
    ready()
    upstream = api(AM, "/api/v2/silences", {
        "matchers": [{"name": "alertname", "value": "Latency", "isRegex": False, "isEqual": True}],
        "startsAt": stamp(-1), "endsAt": stamp(600), "createdBy": "probe", "comment": "member only",
    })["silenceID"]
    silence = api(AF, "/api/v1/silences", {
        "matchers": [{"name": "instance", "op": "=", "value": "muted"}],
        "startsAt": stamp(-1), "endsAt": stamp(600), "comment": "maintenance",
    })
    direct = alert("Direct", instance="visible")
    muted = alert("Direct", instance="muted")
    group = {"environment": "demo", "cluster": "east", "instance": "node"}
    members = [alert(name, severity="warning", **group) for name in ("Latency", "Errors")]
    api(AF, "/api/v2/alerts", [direct, muted, *members])
    reasons = api(AF, "/api/v1/suppression")["muted"]
    assert list(reasons.values()) == [["silence:" + silence["id"]]], reasons

    incident_id = wait(active_incident)
    cycles = api(AF, "/api/v1/gateway")["ticks"]

    def guarded():
        status = api(AF, "/api/v1/gateway")
        assert status["ticks"] >= cycles + 2 and status["firing"] > 0, status
        items = api(AM, "/api/v2/alerts")
        assert [subject(a, incident_id) for a in items] == ["direct"], items

    wait(guarded)
    with urlopen(Request(AM + "/api/v2/silence/" + upstream, method="DELETE"), timeout=4) as response:
        assert response.status == 200
    print("Upstream member-only silence blocked synthetic publication")
    firing = ["firing"]
    closed = ["firing", "resolved"]
    wait(lambda: received(incident_id, direct=firing, warning=firing))
    initial = wait(lambda: published(incident_id, "warning"))

    def renewed():
        leases = published(incident_id, "warning")
        assert all(end > initial[key] for key, end in leases.items()), (initial, leases)
        return leases

    wait(no_loop)
    leases = wait(renewed)
    print("Direct and incident leases renewed; suppression and loop prevention verified")

    critical = alert("Outage", severity="critical", **group)
    api(AF, "/api/v2/alerts", [critical])
    wait(lambda: received(incident_id, direct=firing, warning=closed, critical=firing))
    assert datetime.now(timezone.utc) < leases["warning"], "Old severity expired instead of resolving"
    latest = wait(lambda: published(incident_id, "critical"))
    resolve(AF, [direct, muted, *members, critical])
    wait(lambda: received(incident_id, direct=closed, warning=closed, critical=closed))
    assert datetime.now(timezone.utc) < min(latest.values()), "Leases expired instead of resolving"
    assert not api(AM, "/api/v2/alerts")
    no_loop()
    print("Severity replacement and explicit resolutions verified")


if __name__ == "__main__":
    main()
