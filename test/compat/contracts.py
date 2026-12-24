"""Verify the documented client surface against the Stage 19 baseline."""

import subprocess
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
BASE = "f9fe5ad230cf15384a4514b941fd623b77c1f8f7c6d67422a2712eaebd15be35"
CLIENT = "frontend/src/generated/schema.ts"


with tempfile.TemporaryDirectory() as work:
    directory = Path(work)
    old = directory / "previous.ts"
    old.write_bytes(subprocess.check_output(["git", "show", f"{BASE}:{CLIENT}"], cwd=ROOT))
    current = directory / "current.ts"
    subprocess.run([ROOT / "frontend/node_modules/.bin/openapi-typescript",
                    ROOT / "docs/openapi.yaml", "-o", current], check=True)
    if current.read_bytes() != (ROOT / CLIENT).read_bytes():
        raise SystemExit("Generated API client is stale: npm --prefix frontend run generate")
    check = directory / "check.ts"
    check.write_text("""
import type { paths as Previous } from './previous'
import type { paths as Current } from './current'

type Compatible<A, B> = A extends { responses: infer Old }
  ? B extends { responses: infer New }
    ? Omit<A, 'responses'> extends Omit<B, 'responses'>
      ? New extends Old ? true : false
      : false
    : false
  : true

type Failures = {
  [P in keyof Previous]: {
    [M in keyof Previous[P]]-?: M extends keyof Current[P]
      ? Compatible<Previous[P][M], Current[P][M]> extends true ? never : `${P} ${M & string}`
      : never
  }[keyof Previous[P]]
}[keyof Previous]

const errors: Record<Failures, never> = {}
""")
    subprocess.run([ROOT / "frontend/node_modules/.bin/tsc", "--strict", "--noEmit",
                    "--skipLibCheck", "--target", "es2022", check], cwd=directory, check=True)
    for config in ("alertforge.yaml", "configs/container.yaml", "configs/postgres.yaml",
                   "configs/hybrid.yaml", "configs/monitoring.yaml", "configs/dev.yaml"):
        previous = directory / Path(config).name
        previous.write_bytes(subprocess.check_output(["git", "show", f"{BASE}:{config}"], cwd=ROOT))
        subprocess.run([ROOT / "bin/alertforge", "validate", "--config", previous],
                       cwd=ROOT, check=True)
    print("Stage 19 client types and configuration fixtures accepted")
