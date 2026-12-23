import json
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.request import Request, urlopen


AF = "http://alertforge:9093"
AM = "http://alertmanager:9093"
RECEIVER = "http://localhost:8080"


class Receiver(BaseHTTPRequestHandler):
    batches = []

    def log_request(self, *args):
        pass

    def do_POST(self):
        if self.path != "/notify":
            return self.send_error(404)
        self.batches.append(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
        self.send_response(204)
        self.end_headers()

    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps(self.batches).encode())


def api(host, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    request = Request(host + path, data=data, headers={
        "Content-Type": "application/json", "X-AlertForge-Write": "1",
    })
    with urlopen(request, timeout=4) as response:
        payload = response.read()
        if payload and path.startswith("/api/"):
            return json.loads(payload)


def batches():
    return api(RECEIVER, "/api/batches")


def wait(check, timeout=45):
    deadline = time.monotonic() + timeout
    while True:
        try:
            return check()
        except (OSError, AssertionError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.4)


def ready():
    wait(lambda: api(AM, "/-/ready"))
    wait(lambda: api(AF, "/readyz"))
    wait(batches)


def stamp(seconds):
    return (datetime.now(timezone.utc) + timedelta(seconds=seconds)).isoformat()


def alert(name, **labels):
    return {"labels": {"alertname": name, **labels}, "startsAt": stamp(-5), "endsAt": stamp(600)}


def resolve(host, items):
    api(host, "/api/v2/alerts", [dict(item, endsAt=stamp(-1)) for item in items])


if __name__ == "__main__":
    HTTPServer(("", 8080), Receiver).serve_forever()
