"""Print Markdown tables from the standalone result files."""
import json
import sys
from pathlib import Path
from statistics import median

MIB = 1024**2


def report(path):
    results = json.loads(path.read_text())
    print(results["versions"])
    runs = results["runs"]
    if "rss" in runs[0]["beats"][0]:
        print("| Profile | Sweeps | Seconds | CPU (cores) | First minute MiB | Last minute MiB | Max sampled MiB | Journal |")
        print("|---|---:|---:|---:|---:|---:|---:|---:|")
        for r in runs:
            samples = [b["rss"]/MIB for b in r["beats"]]
            print(f'| {r["profile"]} | {len(samples)} | {r["elapsed"]:.2f} | '
                  f'{r["cpu"]/r["elapsed"]:.3f} | {median(samples[:60]):.1f} | '
                  f'{median(samples[-60:]):.1f} | {max(samples):.1f} | {r.get("journal", "—")} |')
        return
    print("| Alerts | Profile | Runs | Initial alerts/s | Renewals/s | CPU ms/1k renewals | Idle MiB | Loaded MiB | Renewed MiB | Disk MiB |")
    print("|---:|---|---:|---:|---:|---:|---:|---:|---:|---:|")
    for n, profile in sorted({(r["size"], r["profile"]) for r in runs}):
        group = [r for r in runs if (r["size"], r["profile"]) == (n, profile)]
        rate = median(n/r["ingest"]["wall"] for r in group)
        renewal = median(n*len(r["beats"])/sum(b["wall"] for b in r["beats"]) for r in group)
        cpu = median(sum(b["cpu"] for b in r["beats"])*1e6/(n*len(r["beats"])) for r in group)
        memory = [median(r[phase]["rss"] for r in group)/MIB for phase in ("idle", "loaded", "final")]
        disk = median(r["final"]["disk"] for r in group)/MIB
        print(f"| {n:,} | {profile} | {len(group)} | {rate:,.0f} | {renewal:,.0f} | "
              f"{cpu:.1f} | {memory[0]:.1f} | {memory[1]:.1f} | {memory[2]:.1f} | {disk:.1f} |")


for filename in sys.argv[1:]:
    report(Path(filename))
