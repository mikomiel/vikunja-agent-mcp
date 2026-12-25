"""Build one wheel for each platform from the Go program.

    python3 scripts/build_wheels.py VERSION OUTPUT_DIRECTORY

Run it in a clean checkout of the commit that carries the tag vVERSION. One commit, Go version
and Python give the same bytes, so a second run can continue a release.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import os
import re
import subprocess
import tempfile
import time
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
NAME = "vikunja-agent-mcp"
FILE_STEM = "vikunja_agent_mcp"
MODULE = "github.com/mikomiel/vikunja-agent-mcp"
SOURCE = "https://github.com/mikomiel/vikunja-agent-mcp"
SUMMARY = "MCP server that gives agents an issue workflow on Vikunja"
# The licenses of the program, of the Go standard library and of the modules in the program.
LICENSE_EXPRESSION = "Apache-2.0 AND BSD-3-Clause AND MIT"
LICENSE_FILES = ("LICENSE*", "COPYING*", "NOTICE*", "PATENTS*")
# The Linux program is static, so it also runs with musl. Go 1.27 needs macOS 13.
PLATFORMS = {
    ("linux", "amd64"): "manylinux_2_17_x86_64.musllinux_1_2_x86_64",
    ("linux", "arm64"): "manylinux_2_17_aarch64.musllinux_1_2_aarch64",
    ("darwin", "amd64"): "macosx_13_0_x86_64",
    ("darwin", "arm64"): "macosx_13_0_arm64",
    ("windows", "amd64"): "win_amd64",
    ("windows", "arm64"): "win_arm64",
}
VERSION = re.compile(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)")


def run(*command: str, env: dict[str, str] | None = None) -> str:
    done = subprocess.run(command, cwd=ROOT, env=env, capture_output=True, text=True, check=False)
    if done.returncode != 0:
        raise SystemExit(f"{' '.join(command[:3])} failed: {done.stderr.strip()}")
    return done.stdout


def license_files(directory: Path) -> list[Path]:
    return sorted({path for pattern in LICENSE_FILES for path in directory.glob(pattern)})


def build(goos: str, goarch: str, version: str, out: Path) -> tuple[bytes, dict[str, bytes]]:
    """The program for one platform, and the license files that go with it."""
    env = os.environ | {
        "CGO_ENABLED": "0",
        "GOTOOLCHAIN": "local",
        "GOFLAGS": "-mod=readonly -trimpath",
        "GOOS": goos,
        "GOARCH": goarch,
    }
    program = out / f"{goos}-{goarch}"
    run("go", "build", "-buildvcs=true", "-o", str(program), f"./cmd/{NAME}", env=env)
    # The program prints the version that Go recorded, and this is read without running it.
    recorded = re.search(rf"^\s+mod\s+{MODULE}\s+(\S+)", run("go", "version", "-m", str(program)), re.M)
    if not recorded or recorded[1] != f"v{version}":
        raise SystemExit(
            f"the program records {recorded[1] if recorded else 'no version'}, not v{version}: "
            "build a clean checkout of the tagged commit"
        )
    goroot = Path(run("go", "env", "GOROOT").strip())
    directories = {"go": goroot}
    listed = run(
        "go", "list", "-deps", "-f",
        "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Dir}}{{end}}{{end}}", f"./cmd/{NAME}",
        env=env,
    )
    directories.update(line.split("\t") for line in listed.splitlines() if line)
    licenses = {"LICENSE": (ROOT / "LICENSE").read_bytes()}
    for module, directory in sorted(directories.items()):
        found = license_files(Path(directory))
        if not any(path.name.startswith(("LICENSE", "COPYING")) for path in found):
            raise SystemExit(f"{module} has no license file")
        for path in found:
            licenses[f"third_party/{module}/{path.name}"] = path.read_bytes()
    return program.read_bytes(), licenses


def description(readme: str, version: str) -> str:
    """The README for PyPI, where a relative link would lead nowhere."""
    return re.sub(r"\]\((?![a-z]+:|#)([^)\s]+)\)", rf"]({SOURCE}/blob/v{version}/\1)", readme)


def wheel(
    out: Path,
    version: str,
    platform: str,
    program: bytes,
    licenses: dict[str, bytes],
    readme: str,
    epoch: int,
) -> Path:
    info = f"{FILE_STEM}-{version}.dist-info"
    # An installer copies the file under its name, and Windows runs it only with this ending.
    script = f"{NAME}.exe" if platform.startswith("win_") else NAME
    metadata = [
        "Metadata-Version: 2.4",
        f"Name: {NAME}",
        f"Version: {version}",
        f"Summary: {SUMMARY}",
        f"License-Expression: {LICENSE_EXPRESSION}",
        *(f"License-File: {name}" for name in sorted(licenses)),
        f"Project-URL: Repository, {SOURCE}",
        f"Project-URL: Changelog, {SOURCE}/blob/v{version}/CHANGELOG.md",
        "Description-Content-Type: text/markdown",
        "",
        description(readme, version),
    ]
    tags = [f"Tag: py3-none-{one}" for one in platform.split(".")]
    built_by = ["Wheel-Version: 1.0", "Generator: build_wheels.py", "Root-Is-Purelib: false"]
    files = {
        f"{FILE_STEM}-{version}.data/scripts/{script}": (program, 0o755),
        f"{info}/METADATA": ("\n".join(metadata).encode(), 0o644),
        f"{info}/WHEEL": ("\n".join([*built_by, *tags, ""]).encode(), 0o644),
        **{f"{info}/licenses/{name}": (licenses[name], 0o644) for name in sorted(licenses)},
    }
    record = []
    for name, (content, _) in files.items():
        digest = base64.urlsafe_b64encode(hashlib.sha256(content).digest()).rstrip(b"=").decode()
        record.append(f"{name},sha256={digest},{len(content)}")
    record.append(f"{info}/RECORD,,")
    files[f"{info}/RECORD"] = ("\n".join([*record, ""]).encode(), 0o644)

    path = out / f"{FILE_STEM}-{version}-py3-none-{platform}.whl"
    # A zip file cannot hold a time before 1980.
    stamp = time.gmtime(max(epoch, 315532800))[:6]
    with zipfile.ZipFile(path, "w") as archive:
        for name, (content, mode) in files.items():
            entry = zipfile.ZipInfo(name, stamp)
            entry.create_system = 3  # Unix, so that the installer reads the mode.
            entry.external_attr = (0o100000 | mode) << 16
            archive.writestr(entry, content, zipfile.ZIP_DEFLATED, 9)
    return path


def main() -> None:
    parser = argparse.ArgumentParser(description="Build the wheels of one release.")
    parser.add_argument("version", help="MAJOR.MINOR.PATCH, the tag without its v")
    parser.add_argument("out", type=Path, help="the directory for the wheels")
    names = [f"{goos}/{goarch}" for goos, goarch in PLATFORMS]
    parser.add_argument("--only", choices=names, help="build this platform only, for a check")
    options = parser.parse_args()
    if not VERSION.fullmatch(options.version):
        parser.error(f"{options.version!r} is not MAJOR.MINOR.PATCH")
    out = options.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    readme = (ROOT / "README.md").read_text(encoding="utf-8")
    epoch = int(run("git", "log", "-1", "--format=%ct").strip())
    with tempfile.TemporaryDirectory() as work:
        for (goos, goarch), platform in PLATFORMS.items():
            if options.only not in (None, f"{goos}/{goarch}"):
                continue
            program, licenses = build(goos, goarch, options.version, Path(work))
            print(wheel(out, options.version, platform, program, licenses, readme, epoch).name)


if __name__ == "__main__":
    main()
