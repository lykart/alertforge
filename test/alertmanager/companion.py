import json
import sys
from pathlib import Path

from probe import AF, AM, alert, api, batches, ready, resolve, stamp, wait


STATE = Path("/tmp/companion.json")


def grouped(status):
    received = batches()
    for batch in received:
        if batch["status"] == status and batch["groupLabels"] == {"alertname": "NodeDown"}:
            assert batch["version"] == "4" and len(batch["alerts"]) == 2, batch
            assert sorted(a["labels"]["instance"] for a in batch["alerts"]) == ["a", "b"], batch
            assert all(a["status"] == status for a in batch["alerts"]), batch
            return batch
    raise AssertionError((status, received))


def snapshot(silence, recovered=False):
    view = api(AF, "/api/v1/companion")
    assert view["sourceId"] == "am-demo" and view.get("lastSuccess"), view
    alerts = api(AF, "/api/v1/alerts")["data"]
    ids = {a["labels"]["instance"]: a["id"] for a in alerts}
    assert len(alerts) == 3 and set(ids) == {"a", "b", "muted"}, alerts
    for item in alerts:
        status, expected = "firing", ["opened"]
        if recovered:
            if item["id"] == ids["muted"]:
                status, expected = "expired", ["opened", "inferred_end"]
            else:
                status, expected = "resolved", ["opened", "closed"]
        assert item["sourceId"] == "am-demo" and item["status"] == status, item
        events = api(AF, f"/api/v1/alerts/{item['id']}/timeline")["data"]
        kinds = [event["kind"] for event in events]
        assert kinds == expected, kinds
    if recovered:
        assert not view["alerts"] and view["inferred"] == 1, view
    else:
        assert any(s["id"] == silence and s["status"] == "active" for s in view["silences"]), view
        active = {a["id"]: a for a in view["alerts"]}
        assert len(view["alerts"]) == 3 and set(active) == set(ids.values()), view
        muted = active[ids["muted"]]
        assert muted["state"] == "suppressed" and silence in muted["silencedBy"], muted
        assert all(not a["missing"] for a in active.values()), active
    return ids, view


def start():
    previous = api(AF, "/api/v1/companion").get("lastWebhook")
    silence = api(AM, "/api/v2/silences", {
        "matchers": [{"name": "instance", "value": "muted", "isRegex": False, "isEqual": True}],
        "startsAt": stamp(-1), "endsAt": stamp(600), "createdBy": "probe", "comment": "maintenance",
    })["silenceID"]
    items = [alert("NodeDown", instance=i) for i in ("a", "b", "muted")]
    api(AM, "/api/v2/alerts", items)
    batch = wait(lambda: grouped("firing"))

    def delivered():
        ids, view = snapshot(silence)
        assert view.get("lastWebhook") and view["lastWebhook"] != previous, view
        assert not view["truncated"], view
        return ids, view

    ids, before = wait(delivered)
    api(AF, "/api/v2/alertmanager/webhook", batch)
    api(AM, "/api/v2/alerts", [alert("Echo", instance="echo", alertforge_origin="alertforge",
                                    alertforge_source="anonymous")])

    def ignored():
        current, view = snapshot(silence)
        assert current == ids and view["ignored"] > before["ignored"], view
        assert view["lastSuccess"] != before["lastSuccess"], view
        assert any(b["groupLabels"]["alertname"] == "Echo" for b in batches())

    wait(ignored)
    STATE.write_text(json.dumps([silence, items, ids]))
    print("Grouped webhook, silenced member, duplicate and loop marker verified")


def recover():
    silence, items, ids = json.loads(STATE.read_text())
    current, _ = wait(lambda: snapshot(silence))
    assert current == ids, current
    resolve(AM, items)
    wait(lambda: grouped("resolved"))
    current, _ = wait(lambda: snapshot(silence, recovered=True))
    assert current == ids, current
    print("Stable occurrences across restart; webhook and silent recovery verified")


if __name__ == "__main__":
    ready()
    if sys.argv[1] == "start":
        start()
    else:
        recover()
