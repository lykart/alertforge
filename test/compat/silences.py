"""Compare v2 silence responses with AM_BIN/alertmanager v0.35.1."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlencode

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "compatibility"))
from api_v2 import AF, AM, check, request, server


def scenario(address):
    results = {}

    def call(method, path, body=None, status=200):
        if body is not None and not isinstance(body, bytes):
            body = json.dumps(body).encode()
        code, raw = request(address, method, "/api/v2/" + path, body)
        check(code == status, f"{method} {path} {body}: {code} != {status}: {raw}")
        return json.loads(raw) if raw else None

    matcher = dict(name="job", value="api", isRegex=False)
    sample = dict(matchers=[matcher], createdBy="ops", comment="scheduled",
                  startsAt="2099-01-01T01:00:00.123456+01:00", endsAt="2099-01-02")
    for field in sample:
        results[field] = call("POST", "silences", dict(sample, **{field: None}), 422)
    for field in matcher:
        item = dict(matcher, **{field: None})
        results[field] = call("POST", "silences", dict(sample, matchers=[item]), 422)
    for name, body, status in [
        ("empty", b"", 422), ("json", b"{", 400), ("null", b"null", 422),
        ("no matchers", dict(sample, matchers=[]), 422),
        ("bad time", dict(sample, startsAt="invalid"), 400),
        ("equal times", dict(sample, startsAt=sample["endsAt"]), 400),
        ("past", dict(sample, startsAt="2020-01-01", endsAt="2020-01-02"), 400),
        ("unknown", dict(sample, id="unknown"), 404),
        ("empty name", dict(sample, matchers=[dict(matcher, name="")]), 400),
        ("match all", dict(sample, matchers=[dict(matcher, value=".*", isRegex=True)]), 400),
        ("bad regexp", dict(sample, matchers=[dict(matcher, value="[", isRegex=True)]), 400),
    ]:
        results[name] = call("POST", "silences", body, status)
    for method in ("GET", "DELETE"):
        results[method + " bad"] = call(method, "silence/bad", status=422)
        results[method + " missing"] = call(
            method, "silence/00000000-0000-0000-0000-000000000001", status=404)

    def create(**fields):
        return call("POST", "silences", dict(sample, **fields))["silenceID"]

    pending = create(annotations={"ticket": "123"})
    row = call("GET", "silence/" + pending)
    check(row.pop("id") == pending, "wrong pending id")
    del row["updatedAt"]
    results["pending row"] = row
    active = create(comment="negative", startsAt="", matchers=[dict(matcher, isEqual=False)])
    create(comment="regex", startsAt="2099-01-01 02:00:00", matchers=[
        dict(matcher, value="api.*", isRegex=True), dict(matcher, value="old.*", isRegex=True, isEqual=False)])
    for query in ("", "pending=nope", "active=", "pending=false&pending=yes", "filter=%zz",
                  "active=false&pending=false&expired=false",
                  *(urlencode({"filter": items}, doseq=True) for items in [
                      ["job=api"], ["job!=api"], ["job=~api"], ["job=~api.*", "job!~old.*"],
                      ["job=api", "job!=api"], ["job=api", "job=api"]])):
        results["list " + query] = [row["comment"] for row in call("GET", "silences?" + query)]
    for raw in ("", "broken", "job=~["):
        results["bad filter " + raw] = call("GET", "silences?" + urlencode({"filter": raw}), status=400)
    replacement = create(id=pending, matchers=[dict(matcher, value="db")])
    check(replacement != pending, "matcher change reused id")
    for sid in (active, replacement, replacement):
        check(call("DELETE", "silence/" + sid) is None, "non-empty delete response")
    check(call("GET", "silences?expired=false") == [row for row in call("GET", "silences")
                                                    if row["comment"] == "regex"], "expiry failed")
    for sid in (pending, replacement):
        row = call("GET", "silence/" + sid)
        check(row["status"]["state"] == "expired" and row["startsAt"] == row["endsAt"],
              f"wrong cancelled interval: {row}")
    wide = {f"key{i}": "ok" for i in range(17)}
    sid = create(startsAt="", matchers=[dict(matcher, name=k, value=v) for k, v in wide.items()])
    results["wide"] = call("GET", "silence/" + sid)["matchers"]
    call("POST", "alerts", [dict(labels=dict(wide, alertname="Wide")),
                            dict(labels=dict(wide, alertname="Control", key16="different"))])
    for path in ("alerts", "alerts/groups"):
        deadline = time.monotonic() + 3
        while True:
            rows = call("GET", path)
            if path == "alerts/groups":
                rows = [a for g in rows for a in g["alerts"]]
            matched = {a["labels"]["alertname"]: a["status"]["silencedBy"] for a in rows}
            if len(matched) >= 2 or time.monotonic() >= deadline:
                break
            time.sleep(0.05)
        check(matched == {"Wide": [sid], "Control": []}, f"{path}: wrong wide silence: {matched}")
    call("DELETE", "silence/" + sid)
    return results


if __name__ == "__main__":
    version = subprocess.check_output([AM, "--version"], stderr=subprocess.STDOUT, text=True)
    check(version.startswith("alertmanager, version 0.35.1 "), version)
    with tempfile.TemporaryDirectory() as work:
        with server(AM, Path(work)) as address:
            baseline = scenario(address)
        with server(AF, Path(work)) as address:
            observed = scenario(address)
        for step, expected in baseline.items():
            check(observed[step] == expected, f"{step}: {observed[step]} != {expected}")
    print("PASS: v2 silence validation, exact filters, replacement, cancellation and wide matching")
