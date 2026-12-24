"""Verify the documented client surface against the Stage 19 baseline."""

import subprocess
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
BASE = Path(__file__).resolve().parent / "stage19"
CLIENT = "frontend/src/generated/schema.ts"


with tempfile.TemporaryDirectory() as work:
    directory = Path(work)
    old = directory / "previous.ts"
    old.write_bytes((BASE / "schema.ts").read_bytes())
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
    for config in ("alertforge.yaml", "container.yaml", "postgres.yaml",
                   "hybrid.yaml", "monitoring.yaml", "dev.yaml"):
        subprocess.run([ROOT / "bin/alertforge", "validate", "--config", BASE / config],
                       cwd=ROOT, check=True)
    print("Stage 19 client types and configuration fixtures accepted")
