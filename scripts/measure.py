#!/usr/bin/env python3
"""Measure a standalone AlertForge process with a disposable SQLite database."""

import argparse
import http.client
import json
import math
from pathlib import Path
import resource
import socket
import subprocess
import sys
import tempfile
import time


HOST = "127.0.0.1"
POST_PATH = "/api/v2/alerts"
GET_PATH = "/api/v1/alerts?limit=20"
DATABASE = "measure.db"


def random_port():
    with socket.socket() as listener:
        listener.bind((HOST, 0))
        return listener.getsockname()[1]


def wait_ready(server, log_path, port):
    deadline = time.monotonic() + 15
    address = f'"address":"{HOST}:{port}"'.encode()
    while time.monotonic() < deadline:
        status = server.poll()
        if status is not None:
            raise RuntimeError(f"AlertForge exited during startup (status {status})")
        if any(b'"msg":"listening"' in line and address in line
               for line in log_path.read_bytes().splitlines()):
            conn = http.client.HTTPConnection(HOST, port, timeout=1)
            try:
                conn.request("GET", "/readyz")
                response = conn.getresponse()
                response.read()
                if response.status == 200:
                    return
            except (OSError, http.client.HTTPException):
                pass
            finally:
                conn.close()
        time.sleep(0.05)
    raise RuntimeError("AlertForge did not become ready within 15 seconds")


def disk_bytes(directory):
    sizes = []
    for suffix in ("", "-wal", "-shm"):
        try:
            sizes.append((directory / (DATABASE + suffix)).stat().st_size)
        except FileNotFoundError:
            sizes.append(0)
    return tuple(sizes)


def request(conn, method, path, status, body=None):
    headers = {"Content-Type": "application/json"} if body is not None else {}
    start = time.perf_counter_ns()
    conn.request(method, path, body=body, headers=headers)
    response = conn.getresponse()
    data = response.read()
    elapsed_ms = (time.perf_counter_ns() - start) / 1_000_000
    if response.status != status:
        raise RuntimeError(f"{method} {path}: expected HTTP {status}, got {response.status}")
    return elapsed_ms, data


def batch(first, size):
    return json.dumps([
        {
            "labels": {"alertname": "BenchmarkAlert", "instance": f"synthetic-{index}"},
            "annotations": {"summary": "Synthetic benchmark alert"},
        }
        for index in range(first, first + size)
    ]).encode()


def measure(port, args):
    conn = http.client.HTTPConnection(HOST, port, timeout=30)
    post_times = []
    get_times = []
    try:
        for index in range(args.batches):
            payload = batch(index * args.batch_size, args.batch_size)
            elapsed, _ = request(conn, "POST", POST_PATH, 204, payload)
            post_times.append(elapsed)
        for _ in range(args.reads):
            elapsed, body = request(conn, "GET", GET_PATH, 200)
            get_times.append(elapsed)
            if len(json.loads(body)["data"]) != min(20, args.batches * args.batch_size):
                raise RuntimeError("GET returned an unexpected number of alerts")
    finally:
        conn.close()
    return post_times, get_times


def stop(server):
    if server.poll() is None:
        server.terminate()
    try:
        return server.wait(timeout=12)
    except subprocess.TimeoutExpired:
        server.kill()
        return server.wait()


def run(args):
    port = random_port()
    with tempfile.TemporaryDirectory(prefix="alertforge-measure-") as tmp:
        directory = Path(tmp)
        log_path = directory / "server.log"
        (directory / "bench.yaml").write_text(f"""\
apiVersion: alertforge.io/v1alpha1
kind: Configuration
server:
  listen: "{HOST}:{port}"
storage:
  state:
    driver: sqlite
    path: {DATABASE}
auth:
  default:
    type: none
""", encoding="utf-8")
        with log_path.open("wb") as log:
            server = subprocess.Popen(
                [str(args.binary.resolve()), "serve", "--config", "bench.yaml"],
                cwd=directory, stdout=log, stderr=subprocess.STDOUT,
            )
            try:
                wait_ready(server, log_path, port)
                before = disk_bytes(directory)
                post_times, get_times = measure(port, args)
                after = disk_bytes(directory)
            finally:
                status = stop(server)
            if status != 0:
                raise RuntimeError(f"AlertForge did not shut down cleanly (status {status})")

    peak_rss = resource.getrusage(resource.RUSAGE_CHILDREN).ru_maxrss
    if sys.platform == "linux":
        peak_rss *= 1024
    print(f"SQLite: {args.batches} POST batches of {args.batch_size}, {args.reads} GET requests")
    for method, samples in (("POST", post_times), ("GET ", get_times)):
        samples.sort()
        p50 = samples[math.ceil(0.50 * len(samples)) - 1]
        p95 = samples[math.ceil(0.95 * len(samples)) - 1]
        print(f"{method} latency: p50={p50:.3f} ms  p95={p95:.3f} ms")
    print(f"Peak server RSS: {peak_rss:,} bytes")
    print(f"SQLite file lengths: {sum(before):,} -> {sum(after):,} bytes "
          f"(growth {sum(after) - sum(before):+,})")
    for name, start, end in zip(("main", "WAL", "SHM"), before, after):
        print(f"  {name}: {start:,} -> {end:,} bytes (growth {end - start:+,})")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default=Path("bin/alertforge"))
    parser.add_argument("--batches", type=int, default=200)
    parser.add_argument("--batch-size", type=int, default=100)
    parser.add_argument("--reads", type=int, default=200)
    args = parser.parse_args()
    if args.batches < 1 or args.reads < 1 or not 1 <= args.batch_size <= 1000:
        parser.error("batches and reads must be positive; batch size must be 1–1000")
    if sys.platform not in ("darwin", "linux"):
        parser.error("peak RSS measurement requires macOS or Linux")
    try:
        run(args)
    except (OSError, RuntimeError, http.client.HTTPException, ValueError, KeyError) as err:
        parser.exit(1, f"Benchmark failed: {err}\n")


if __name__ == "__main__":
    main()
