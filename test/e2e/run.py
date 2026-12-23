import os
import secrets
import subprocess
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parent


def main():
    project = "alertforge-e2e-" + secrets.token_hex(6)
    with tempfile.TemporaryDirectory(dir=ROOT, prefix=".tokens-") as directory:
        for name in ("prometheus", "vmalert", "reader"):
            path = Path(directory, name)
            path.write_text(secrets.token_urlsafe(32))
            path.chmod(0o444)  # Different container UIDs; parent directory is private.

        def compose(*args):
            subprocess.run(
                ["docker", "compose", "-p", project, "-f", "compose.yaml", *args],
                cwd=ROOT, env=dict(os.environ, TOKEN_DIR=directory), check=True,
            )

        def probe(phase):
            compose("exec", "-T", "receiver", "python", "/probe.py", phase)

        try:
            compose("up", "-d", "--wait", "history")
            compose("run", "--rm", "hybrid", "migrate")
            compose("stop", "history")
            compose("up", "-d", "receiver", "hybrid", "pressure", "alertforge",
                    "prometheus", "victoria-metrics", "vmalert")
            probe("offline")
            compose("stop", "hybrid")
            probe("deadline")
            compose("start", "hybrid")
            probe("expired")
            compose("up", "-d", "--wait", "history")
            probe("export")
            probe("resends")
            compose("stop", "alertforge")
            probe("outage")
            compose("start", "alertforge")
            probe("recovery")
        finally:
            compose("down", "-v", "--timeout", "5")


if __name__ == "__main__":
    main()
