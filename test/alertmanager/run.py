import argparse
import secrets
import subprocess
from pathlib import Path


ROOT = Path(__file__).resolve().parent


def main():
    parser = argparse.ArgumentParser()
    phases = ["companion", *(p.name.split(".")[0] for p in ROOT.glob("*.compose.yaml"))]
    parser.add_argument("phase", choices=phases)
    phase = parser.parse_args().phase
    command = ["docker", "compose", "-p", "af-am-" + secrets.token_hex(6), "-f", "compose.yaml"]
    if phase != "companion":
        command.extend(["-f", phase + ".compose.yaml"])

    def compose(*args):
        subprocess.run([*command, *args], cwd=ROOT, check=True)

    def probe(step):
        compose("exec", "-T", "receiver", "python", "-B", f"/{phase}.py", step)

    try:
        compose("up", "-d")
        probe("start")
        if phase == "companion":
            compose("restart", "alertforge")
            probe("recover")
    except Exception:
        compose("logs", "--tail", "40")
        raise
    finally:
        compose("down", "-v", "--timeout", "5")


if __name__ == "__main__":
    main()
