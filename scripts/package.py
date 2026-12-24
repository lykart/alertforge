#!/usr/bin/env python3
"""Build a local release from committed files without tagging the source checkout."""

import gzip
import hashlib
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]


def build(repo, version):
    snapshot = version is None
    def run(*args):
        subprocess.run(args, cwd=repo, check=True)

    run("git", "clone", "--quiet", "--no-tags", "--single-branch", str(ROOT), ".")
    run("git", "remote", "set-url", "origin", "https://github.com/lykart/alertforge.git")
    if version:
        run("git", "tag", "v" + version)
    run("goreleaser", "check")
    run("goreleaser", "release", "--skip=announce,publish" if version else "--snapshot")
    dist = repo / "dist"
    if not version:
        [sample] = dist.glob("alertforge_*_linux_amd64.tar.gz")
        version = sample.name.split("_")[1]
    sums = dist / "checksums.txt"
    artifacts = [sums]
    native = platform.system().lower() + "_" + {"x86_64": "amd64", "aarch64": "arm64"}.get(
        platform.machine(), platform.machine())
    for target in ("linux_amd64", "linux_arm64", "darwin_arm64"):
        archive = dist / f"alertforge_{version}_{target}.tar.gz"
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        if f"{digest}  {archive.name}" not in sums.read_text().splitlines():
            raise RuntimeError(f"Checksum mismatch: {archive.name}")
        with tarfile.open(archive) as package:
            names = set(package.getnames())
            required = {"alertforge", "alertforge.yaml", "LICENSE", "docs/install.md", "docs/openapi.yaml",
                        "docs/ha.md", "docs/access.md", "docs/transfer.md", "docs/helm.md",
                        "deploy/helm/alertforge/Chart.yaml", "deploy/helm/alertforge/templates/_helpers.tpl"}
            if not required <= names or any(Path(n).name == "IMPLEMENTATION.md" or
                                             Path(n).suffix in {".db", ".dsn", ".key"} for n in names):
                raise RuntimeError(f"Unexpected contents: {archive.name}")
            if target == native:
                install = dist / "trial"
                package.extractall(install, filter="data")
                binary = install / "alertforge"
                if subprocess.check_output([binary, "version"], cwd=install, text=True).strip() != f"alertforge {version}":
                    raise RuntimeError("Unexpected binary version")
                subprocess.run([binary, "validate"], cwd=install, check=True)
                subprocess.run([binary, "migrate"], cwd=install, check=True)
                subprocess.run(["helm", "lint", "--strict", "deploy/helm/alertforge"], cwd=install, check=True)
        artifacts.append(archive)

    if snapshot:
        if not (dist / "trial").exists():
            raise RuntimeError(f"No native archive for {native}")
        print("Snapshot archives, checksums and native installation verified:", version)
        return artifacts

    image = "alertforge:" + version
    run("docker", "build", "--build-arg", "VERSION=" + version, "-t", image, ".")
    arch, user = subprocess.check_output(
        ["docker", "image", "inspect", "--format", "{{.Architecture}} {{.Config.User}}", image],
        text=True,
    ).split()
    if user != "65532:65532":
        raise RuntimeError("Unexpected image user")
    run("docker", "run", "--rm", "--read-only", image, "validate")
    saved = dist / f"alertforge_{version}_image_linux_{arch}.tar.gz"
    with gzip.open(saved, "wb", compresslevel=6) as output:
        with subprocess.Popen(["docker", "save", image], stdout=subprocess.PIPE) as proc:
            shutil.copyfileobj(proc.stdout, output)
            if proc.wait() != 0:
                raise RuntimeError("Cannot export image")
    with sums.open("a") as out:
        out.write(f"{hashlib.sha256(saved.read_bytes()).hexdigest()}  {saved.name}\n")
    return [*artifacts, saved]


if __name__ == "__main__":
    if sys.argv[1:] == ["--verify"]:
        with tempfile.TemporaryDirectory() as work:
            build(Path(work), None)
        sys.exit(0)
    if len(sys.argv) != 2 or not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", sys.argv[1]):
        sys.exit("Expected a numeric release version, e.g. 0.1.0")
    version = sys.argv[1]
    if subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT):
        sys.exit("Commit changes before packaging")
    destination = ROOT / "dist" / ("v" + version)
    if destination.exists():
        sys.exit("Release directory already exists")
    with tempfile.TemporaryDirectory() as work:
        files = build(Path(work), version)
        destination.mkdir(parents=True)
        for path in files:
            shutil.copyfile(path, destination / path.name)
    print("Release ready:", destination.relative_to(ROOT))
