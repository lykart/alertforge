"""Verify acknowledged alert identities across abrupt single-process restart."""
import argparse
import datetime as dt
import json
import socket
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

from standalone import configure


def restart(binary, profile, size):
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        (root / "data").mkdir()
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            addr = "127.0.0.1:%d" % sock.getsockname()[1]
        args, ready = configure(root, addr, profile)
        url = "http://" + addr
        api = url + "/api/v2/alerts"
        start = dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=1)
        end = start + dt.timedelta(hours=1)
        expected = {f"node-{i}" for i in range(size)}
        for attempt in range(2):
            with subprocess.Popen([binary, *args], cwd=root, stdout=subprocess.DEVNULL,
                                  stderr=subprocess.DEVNULL) as proc:
                try:
                    for _ in range(300):
                        try:
                            with urllib.request.urlopen(url + ready, timeout=5):
                                break
                        except OSError:
                            if proc.poll() is not None:
                                raise RuntimeError("startup failed")
                            time.sleep(.05)
                    else:
                        raise TimeoutError(ready)
                    if attempt:
                        with urllib.request.urlopen(api, timeout=30) as response:
                            rows = json.load(response)
                        actual = {r["labels"]["instance"] for r in rows}
                        if not actual <= expected or len(actual) != len(rows):
                            raise RuntimeError("unexpected identity")
                        return dict(profile=profile, acknowledged=size, recovered=len(actual))
                    for offset in range(0, size, 1000):
                        rows = [dict(labels=dict(alertname="HighLoad", instance=f"node-{i}"),
                                     startsAt=start.isoformat(), endsAt=end.isoformat())
                                for i in range(offset, offset+1000)]
                        request = urllib.request.Request(api, data=json.dumps(rows).encode(),
                                                         headers={"Content-Type": "application/json"})
                        with urllib.request.urlopen(request, timeout=30) as response:
                            response.read()
                finally:
                    proc.kill()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("am", type=Path)
    parser.add_argument("af", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    runs = [restart(binary.resolve(), profile, 10000) for _ in range(3)
            for binary, profile in [(args.am, "am"), (args.af, "shadow")]]
    args.output.parent.mkdir(exist_ok=True, parents=True)
    args.output.write_text(json.dumps(runs, indent=2) + "\n")
    print(runs)
