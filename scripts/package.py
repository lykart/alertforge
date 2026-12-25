#!/usr/bin/env python3
"""Build a local release from committed files without tagging the source checkout."""

import gzip
import hashlib
import platform
import posixpath
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path
from urllib.parse import unquote, urlsplit


ROOT = Path(__file__).resolve().parents[1]


def check_links(package, names):
    for name in names:
        if not name.endswith(".md"):
            continue
        text = package.extractfile(name).read().decode()
        for inline, reference in re.findall(r"\]\(([^ )]+)\)|^\[[^\]]+\]:\s*(\S+)", text, re.M):
            url = urlsplit(inline or reference)
            if url.scheme or url.netloc or not url.path:
                continue
            target = posixpath.normpath(posixpath.join(posixpath.dirname(name), unquote(url.path)))
            if target not in names and not any(item.startswith(target + "/") for item in names):
                raise RuntimeError(f"Broken archive link in {name}: {url.path}")


def build(repo, version, image_only=False):
    snapshot = version is None
    def run(*args):
        subprocess.run(args, cwd=repo, check=True)

    run("git", "clone", "--quiet", "--no-tags", "--no-checkout", str(ROOT), ".")
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    run("git", "checkout", "--quiet", "--detach", revision)
    if image_only:
        dist = repo / "dist"
        dist.mkdir()
        sums = dist / "image-checksums.txt"
        return [sums, build_image(repo, version, revision, sums)]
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
            check_links(package, names)
            required = {"alertforge", "alertforge.yaml", "examples/alertforge.full.yaml", "examples/postgres.yaml",
                        "examples/hybrid.yaml", "deploy/compose/configs/dev.yaml",
                        "LICENSE", "docs/guides/install.md", "docs/openapi.yaml",
                         "docs/guides/ha.md", "docs/guides/access.md", "docs/guides/transfer.md", "docs/guides/helm.md",
                         "docs/images/overview.png", "docs/images/incidents.png", "docs/images/replay.png",
                         "docs/images/correlation.png", "docs/images/routing.png", "docs/images/comparison.png",
                         "docs/reference/configuration.md", "frontend/src/routing-example.yaml",
                         "docs/benchmarks/performance.md", "examples/migration/alertmanager.yaml",
                         "deploy/helm/alertforge/Chart.yaml", "deploy/helm/alertforge/templates/_helpers.tpl",
                         "deploy/helm/alertforge/values.schema.json", "deploy/helm/alertforge/README.md",
                         "examples/rules/suppression.yaml", "examples/rules/candidate.yaml",
                         "examples/rules/tests.yaml", "examples/integrations/local.yaml",
                         "examples/notifications/receivers.yaml", "examples/notifications/templates/telegram.tmpl",
                         "examples/notifications/templates/incident.tmpl"}
            required.update(path.relative_to(repo).as_posix() for path in (repo / "examples/production").rglob("*")
                            if path.is_file() and path.name != ".gitignore")
            private = {"IMPLEMENTATION.md", "security_best_practices_report.md", ".env"}
            if not required <= names or any(Path(n).name in private or Path(n).name.startswith(".env.") or
                                             Path(n).suffix.lower() in {".db", ".dsn", ".key", ".log", ".pem"} or
                                             ".sqlite" in Path(n).name.lower() for n in names):
                raise RuntimeError(f"Unexpected contents: {archive.name}")
            if target == native:
                install = dist / "trial"
                package.extractall(install, filter="data")
                binary = install / "alertforge"
                if subprocess.check_output([binary, "version"], cwd=install, text=True).strip() != f"alertforge {version}":
                    raise RuntimeError("Unexpected binary version")
                subprocess.run([binary, "validate"], cwd=install, check=True)
                for config in ("alertforge.full", "postgres", "hybrid"):
                    subprocess.run([binary, "validate", "--config", f"examples/{config}.yaml"], cwd=install, check=True)
                subprocess.run([binary, "check-rules", "--rules", "examples/rules/candidate.yaml",
                                "--fixtures", "examples/rules/tests.yaml"], cwd=install, check=True)
                subprocess.run([binary, "migrate"], cwd=install, check=True)
                subprocess.run(["helm", "lint", "--strict", "deploy/helm/alertforge"], cwd=install, check=True)
        artifacts.append(archive)

    if snapshot:
        if not (dist / "trial").exists():
            raise RuntimeError(f"No native archive for {native}")
        print("Snapshot archives, checksums and native installation verified:", version)
        return artifacts

    return [*artifacts, build_image(repo, version, revision, sums)]


def build_image(repo, version, revision, sums):
    image = "alertforge:" + version
    subprocess.run(["docker", "build", "--provenance=false", "--build-arg", "VERSION=" + version,
                    "--label", "org.opencontainers.image.revision=" + revision, "-t", image, "."],
                   cwd=repo, check=True)
    arch, user = subprocess.check_output(
        ["docker", "image", "inspect", "--format", "{{.Architecture}} {{.Config.User}}", image],
        text=True,
    ).split()
    if user != "65532:65532":
        raise RuntimeError("Unexpected image user")
    subprocess.run(["docker", "run", "--rm", "--read-only", image, "validate"], check=True)
    if subprocess.check_output(["docker", "run", "--rm", "--read-only", image, "version"],
                               text=True).strip() != f"alertforge {version}":
        raise RuntimeError("Unexpected image version")
    saved = sums.parent / f"alertforge_{version}_image_linux_{arch}.tar.gz"
    with gzip.open(saved, "wb", compresslevel=6) as output:
        with subprocess.Popen(["docker", "save", image], stdout=subprocess.PIPE) as proc:
            shutil.copyfileobj(proc.stdout, output)
            if proc.wait() != 0:
                raise RuntimeError("Cannot export image")
    with sums.open("a") as out:
        out.write(f"{hashlib.sha256(saved.read_bytes()).hexdigest()}  {saved.name}\n")
    return saved


if __name__ == "__main__":
    if sys.argv[1:] == ["--verify"]:
        with tempfile.TemporaryDirectory() as work:
            build(Path(work), None)
        sys.exit(0)
    image_only = sys.argv[2:] == ["--image-only"]
    if (len(sys.argv) != 2 and not image_only) or not re.fullmatch(r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}(?:-rc\.[1-9][0-9]*)?", sys.argv[1]):
        sys.exit("Expected a release version, e.g. 0.1.0 or 0.1.0-rc.1")
    version = sys.argv[1]
    if subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT):
        sys.exit("Commit changes before packaging")
    destination = ROOT / "dist" / ("v" + version)
    if destination.exists():
        sys.exit("Release directory already exists")
    with tempfile.TemporaryDirectory() as work:
        files = build(Path(work), version, image_only)
        destination.mkdir(parents=True)
        for path in files:
            shutil.copyfile(path, destination / path.name)
    print("Release ready:", destination.relative_to(ROOT))
