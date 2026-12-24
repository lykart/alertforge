"""Run from the repository root: AM_BIN=/path/to/v0.35.1 python3 -B test/compat/amtool.py"""

import json
from pathlib import Path
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "compatibility"))
from api_v2 import AF, AM, check, server


AMTOOL = AM.with_name("amtool")


def scenario(address, root):
    warnings = set()

    def cli(*args):
        result = subprocess.run(
            [AMTOOL, f"--alertmanager.url=http://{address}", "--output=json", *args],
            cwd=root, env={"HOME": str(root)}, capture_output=True, text=True, timeout=10)
        check(result.returncode == 0, f"{args}: {result.stderr or result.stdout}")
        for line in result.stderr.splitlines():
            if line not in warnings:
                print(line, file=sys.stderr)
                warnings.add(line)
        return result.stdout.strip()

    def query(resource, *args):
        rows = json.loads(cli(resource, "query", *args))
        for row in rows:
            for key in ("startsAt", "endsAt", "updatedAt"):
                del row[key]
        return rows

    cluster = json.loads(cli("cluster", "show"))
    check(cluster["status"] == "disabled", f"unexpected cluster: {cluster}")
    matcher = "team=ops"
    cli("alert", "add", "Latency", matcher, "--annotation=summary=high")
    alert, = query("alert", matcher)
    check(alert["status"]["state"] == "active", f"not active: {alert}")
    check(query("alert", "team=other") == [], "alert filter ignored")

    silence_id = cli("silence", "add", matcher, "--author=test", "--comment=maintenance")

    def silence(state, *args):
        row, = query("silence", matcher, *args)
        check(row.pop("id") == silence_id and row["status"]["state"] == state,
              f"unexpected {state} silence: {row}")
        return row

    active = silence("active")
    cli("silence", "update", silence_id, "--comment=extended", "--duration=2h")
    updated = silence("active", "--created-by=test", "--within=3h")
    check(updated["comment"] == "extended", f"update lost: {updated}")
    check(query("silence", "--within=1h") == [], "duration not extended")
    check(query("alert") == [], "silenced alert still active")
    suppressed, = query("alert", "--silenced")
    status = suppressed["status"]
    check(status["state"] == "suppressed" and status.pop("silencedBy") == [silence_id],
          f"wrong suppression: {suppressed}")

    cli("silence", "expire", silence_id)
    check(query("silence") == [], "expired silence still active")
    expired = silence("expired", "--expired")
    check(query("alert") == [alert], "alert did not return after expiry")
    matchers = ("job!=test", "region=~us.*", "env!~dev.*")
    pending_id = cli("silence", "add", *matchers, "--author=ops", "--comment=scheduled",
                     "--annotation=ticket=123", "--start=2099-01-01T00:00:00Z")
    check(query("silence", "--created-by=test") == [], "wrong creator")
    check(query("silence", "region=us-east") == [], "expected exact matcher lookup")
    cli("silence", "update", pending_id, "--comment=rescheduled", "--duration=2h")
    pending, = json.loads(cli("silence", "query", "--id=" + pending_id))
    check(pending["status"]["state"] == "pending" and pending["annotations"] == {"ticket": "123"}
          and pending["endsAt"] == "2099-01-01T02:00:00.000Z", f"wrong schedule: {pending}")
    check(json.loads(cli("silence", "query", *matchers)) == [pending], "matcher query mismatch")
    check(pending.pop("id") == pending_id, "pending silence replaced")
    del pending["updatedAt"]
    cli("silence", "expire", pending_id, silence_id)
    check(query("silence") == [], "pending silence survived expiry")
    cancelled, = query("silence", "--expired", "--id=" + pending_id)
    check(cancelled.pop("id") == pending_id, "wrong cancelled silence")
    return {"cluster": cluster, "alert": alert, "silence": active,
            "updated": updated, "suppressed": suppressed, "expired": expired,
            "pending": pending, "cancelled": cancelled}


if __name__ == "__main__":
    for binary in (AMTOOL, AM):
        version = subprocess.check_output([binary, "--version"], stderr=subprocess.STDOUT, text=True)
        check(version.startswith(f"{binary.name}, version 0.35.1 "), version)
    with tempfile.TemporaryDirectory() as work:
        root = Path(work)
        with server(AM, root) as address:
            baseline = scenario(address, root)
        with server(AF, root) as address:
            observed = scenario(address, root)
        for step, expected in baseline.items():
            check(observed[step] == expected, f"{step}: {observed[step]} != {expected}")
    print("PASS: amtool v0.35.1 cluster, alerts and silence lifecycle")
