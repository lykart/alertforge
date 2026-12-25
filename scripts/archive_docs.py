"""Stage Markdown with revision-specific links to files outside binary archives."""

import posixpath
import re
import shutil
import subprocess
from pathlib import Path


def main():
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    destination = Path("bin/archive-docs")
    if destination.exists():
        shutil.rmtree(destination)
    files = subprocess.check_output(["git", "ls-files", "docs/*.md"], text=True).splitlines()
    for name in files:
        source = Path(name)
        target = destination / source.relative_to("docs")
        target.parent.mkdir(parents=True, exist_ok=True)

        def link(match):
            path = posixpath.normpath(posixpath.join(source.parent, match[1]))
            if not path.startswith(("test/", "backend/")):
                return match[0]
            if not Path(path).is_file():
                raise ValueError(f"{name}: missing source link {path}")
            return f"](https://github.com/lykart/alertforge/blob/{revision}/{path}"

        target.write_text(re.sub(r"\]\(((?:\.\./)+(?:backend|test)/[^)#\s]+)", link, source.read_text()))


if __name__ == "__main__":
    main()
