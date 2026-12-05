#!/usr/bin/env python3
"""Build Hoshiki release archives: static executables for every platform.

The Release workflow runs this for each published GitHub release. It also runs
locally:

    python3 tools/release.py targets
    python3 tools/release.py build --version v0.0.0-local --target linux/amd64
    python3 tools/release.py checksums --version v0.0.0-local

Each archive holds a CGO_ENABLED=0 executable, the license, the notices of all
third-party code linked into that executable, and the example configuration.
"""

from __future__ import annotations

import argparse
import concurrent.futures
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile

ROOT = Path(__file__).resolve().parent.parent

# Every platform where ./cmd/hoshiki builds and runs with CGO_ENABLED=0, as
# GOOS/GOARCH plus the GOARM level for 32-bit ARM Linux (v6 for the Raspberry Pi
# Zero and 1, v7 for later boards). The pure Go SQLite driver (modernc.org/libc)
# rules out aix, dragonfly, solaris, plan9, wasm, big-endian ppc64, MIPS and some
# BSD ports; ios and most android ports need cgo. android/arm64 links, but
# without cgo Go cannot read Android's DNS settings, so sign-in, avatars and mail
# would fail. Recheck with `go tool dist list` when Go or the driver changes.
TARGETS = (
    "darwin/amd64",
    "darwin/arm64",
    "freebsd/386",
    "freebsd/amd64",
    "freebsd/arm",
    "freebsd/arm64",
    "illumos/amd64",
    "linux/386",
    "linux/amd64",
    "linux/arm/6",
    "linux/arm/7",
    "linux/arm64",
    "linux/loong64",
    "linux/ppc64le",
    "linux/riscv64",
    "linux/s390x",
    "netbsd/amd64",
    "openbsd/amd64",
    "openbsd/arm64",
    "windows/386",
    "windows/amd64",
    "windows/arm64",
)

# Repository files shipped next to the executable.
DOCUMENTS = (
    "LICENSE",
    "README.md",
    "config.example.yaml",
    "secrets.example.yaml",
    "deploy/hoshiki.service",
    "deploy/nginx.conf.example",
)

# Third-party works compiled into the executable through internal/web/assets.
EMBEDDED_NOTICES = (
    ("Cormorant Garamond font", ("internal/web/assets/fonts/OFL-CormorantGaramond.txt",)),
    ("Noto Serif TC font", ("internal/web/assets/fonts/OFL-NotoSerifTC.txt",)),
    (
        "OpenCC.js 1.4.2 and its OpenCC dictionaries",
        (
            "internal/web/assets/vendor/opencc/1.4.2/LICENSE",
            "internal/web/assets/vendor/opencc/1.4.2/Apache-2.0.txt",
            "internal/web/assets/vendor/opencc/1.4.2/THIRD_PARTY_LICENSES.md",
        ),
    ),
)

# A release tag is a semantic version with a leading v, which is also what Go
# modules require for the tag to be usable as a module version.
VERSION = re.compile(r"v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?")

# License, notice and patent files at a module root, such as LICENSE,
# LICENSE.md, COPYING or LICENSE-SQLITE.
LICENSE_FILE = re.compile(r"(?:[\w-]*[-_.])?(?:LICEN[CS]E|COPYING|COPYRIGHT|NOTICE|PATENTS|UNLICENSE)(?:[-_.][\w.-]*)?", re.IGNORECASE)

# Zip archives cannot record times before 1980.
ZIP_EPOCH = 315532800


class ReleaseError(Exception):
    pass


def go(*args: str, env: dict[str, str] | None = None) -> str:
    result = subprocess.run(["go", *args], cwd=ROOT, env=env, capture_output=True, text=True)
    if result.returncode != 0:
        raise ReleaseError(f"go {' '.join(args)} failed:\n{result.stderr.strip()}")
    return result.stdout


def check_version(version: str) -> str:
    if not VERSION.fullmatch(version):
        raise ReleaseError(f"release tag {version!r} is not a semantic version such as v1.2.3 or v1.2.3-rc.1")
    return version


def split_target(target: str) -> tuple[str, str, str]:
    if target not in TARGETS:
        raise ReleaseError(f"unsupported target {target!r}; run `release.py targets` for the list")
    goos, goarch, *arm = target.split("/")
    return goos, goarch, arm[0] if arm else ""


def platform(target: str) -> str:
    goos, goarch, goarm = split_target(target)
    return f"{goos}_{goarch}" + (f"v{goarm}" if goarm else "")


def archive_name(version: str, target: str) -> str:
    suffix = ".zip" if target.startswith("windows/") else ".tar.gz"
    return f"hoshiki_{version.removeprefix('v')}_{platform(target)}{suffix}"


def source_epoch() -> int:
    """Timestamp for archive entries, so the same commit packs identically."""
    if os.environ.get("SOURCE_DATE_EPOCH"):
        return int(os.environ["SOURCE_DATE_EPOCH"])
    result = subprocess.run(["git", "log", "-1", "--format=%ct"], cwd=ROOT, capture_output=True, text=True)
    return int(result.stdout.strip()) if result.returncode == 0 and result.stdout.strip() else ZIP_EPOCH


def build(version: str, target: str, staging: Path) -> Path:
    goos, goarch, goarm = split_target(target)
    binary = staging / platform(target) / ("hoshiki.exe" if goos == "windows" else "hoshiki")
    binary.parent.mkdir(parents=True)
    env = dict(os.environ, CGO_ENABLED="0", GOOS=goos, GOARCH=goarch, GOWORK="off")
    env.pop("GOARM", None)
    if goarm:
        env["GOARM"] = goarm
    go("build", "-trimpath", "-ldflags", f"-s -w -X main.version={version}", "-o", str(binary), "./cmd/hoshiki", env=env)
    return binary


def check_binary(version: str, target: str, binary: Path) -> None:
    """Apply the public module boundary and, on the build host, run the binary."""
    result = subprocess.run(
        [sys.executable, str(ROOT / "tools/check-public-boundary.py"), "--binary", str(binary)],
        cwd=ROOT,
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        raise ReleaseError(f"{target}: {result.stderr.strip() or result.stdout.strip()}")
    host = go("env", "GOHOSTOS").strip() + "/" + go("env", "GOHOSTARCH").strip()
    if target == host:
        printed = subprocess.run([str(binary), "version"], capture_output=True, text=True, timeout=60).stdout.strip()
        if printed != version:
            raise ReleaseError(f"{target}: `hoshiki version` printed {printed!r}, expected {version!r}")


def linked_modules(binary: Path) -> tuple[str, list[tuple[str, str]]]:
    """Return the Go release and the modules recorded in the executable."""
    lines = go("version", "-m", str(binary)).splitlines()
    toolchain = lines[0].rsplit(" ", 1)[-1]
    modules: list[tuple[str, str]] = []
    for line in lines[1:]:
        fields = line.strip().split("\t")
        if fields[0] == "dep":
            modules.append((fields[1], fields[2]))
        elif fields[0] == "=>":
            if len(fields) < 3 or not fields[2].startswith("v"):
                raise ReleaseError(f"{binary.name}: a local module replacement cannot ship in a release")
            modules[-1] = (fields[1], fields[2])
    return toolchain, modules


def module_directories(modules: list[tuple[str, str]]) -> dict[tuple[str, str], Path]:
    if not modules:
        return {}
    output = go("mod", "download", "-json", *(f"{path}@{version}" for path, version in modules), env=dict(os.environ, GOWORK="off"))
    decoder, index, directories = json.JSONDecoder(), 0, {}
    while True:
        while index < len(output) and output[index].isspace():
            index += 1
        if index == len(output):
            return directories
        module, index = decoder.raw_decode(output, index)
        if module.get("Error"):
            raise ReleaseError(f"{module['Path']}@{module['Version']}: {module['Error']}")
        directories[(module["Path"], module["Version"])] = Path(module["Dir"])


def license_texts(directory: Path, module: str) -> list[tuple[str, str]]:
    files = sorted(item for item in directory.iterdir() if item.is_file() and not item.name.endswith(".go") and LICENSE_FILE.fullmatch(item.name))
    if not files:
        raise ReleaseError(f"no license file found for {module}; add its notice before releasing")
    return [(item.name, item.read_text(encoding="utf-8", errors="replace")) for item in files]


def notices(version: str, target: str, binary: Path) -> str:
    toolchain, modules = linked_modules(binary)
    directories = module_directories(modules)
    goroot = Path(go("env", "GOROOT").strip())
    text = io.StringIO()
    text.write(f"Third-party notices for Hoshiki {version} ({target})\n\n")
    text.write("Hoshiki itself is under the MIT License in LICENSE. The executable also contains\n")
    text.write("the software below, each under the license reproduced in its section.\n")

    def section(title: str, files: list[tuple[str, str]]) -> None:
        text.write("\n" + "=" * 78 + "\n" + title + "\n" + "=" * 78 + "\n")
        for name, body in files:
            text.write(f"\n--- {name} ---\n\n{body.strip()}\n")

    section(f"Go {toolchain.removeprefix('go')} runtime and standard library", [(name, (goroot / name).read_text(encoding="utf-8")) for name in ("LICENSE", "PATENTS") if (goroot / name).is_file()])
    for path, module_version in modules:
        section(f"{path} {module_version}", license_texts(directories[(path, module_version)], path))
    for title, paths in EMBEDDED_NOTICES:
        section(f"{title} (embedded web assets)", [(Path(path).name, (ROOT / path).read_text(encoding="utf-8")) for path in paths])
    return text.getvalue()


def directories_of(root: str, names: list[str]) -> list[str]:
    found = {root}
    for name in names:
        parts = name.split("/")[:-1]
        for depth in range(1, len(parts) + 1):
            found.add(root + "/" + "/".join(parts[:depth]))
    return sorted(found)


def write_tar(path: Path, root: str, entries: list[tuple[str, bytes, int]], epoch: int) -> None:
    def normalized(info: tarfile.TarInfo, mode: int) -> tarfile.TarInfo:
        info.mode, info.mtime, info.uid, info.gid, info.uname, info.gname = mode, epoch, 0, 0, "", ""
        return info

    with path.open("wb") as raw, gzip.GzipFile(filename="", mode="wb", fileobj=raw, compresslevel=9, mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.PAX_FORMAT) as archive:
            for directory in directories_of(root, [name for name, _, _ in entries]):
                info = tarfile.TarInfo(directory)
                info.type = tarfile.DIRTYPE
                archive.addfile(normalized(info, 0o755))
            for name, data, mode in entries:
                info = tarfile.TarInfo(f"{root}/{name}")
                info.size = len(data)
                archive.addfile(normalized(info, mode), io.BytesIO(data))


def write_zip(path: Path, root: str, entries: list[tuple[str, bytes, int]], epoch: int) -> None:
    stamp = time.gmtime(max(epoch, ZIP_EPOCH))[:6]
    with zipfile.ZipFile(path, "w") as archive:
        for directory in directories_of(root, [name for name, _, _ in entries]):
            info = zipfile.ZipInfo(directory + "/", stamp)
            info.create_system, info.external_attr = 3, (0o040755 << 16) | 0x10
            archive.writestr(info, b"")
        for name, data, mode in entries:
            info = zipfile.ZipInfo(f"{root}/{name}", stamp)
            info.create_system, info.external_attr = 3, (0o100000 | mode) << 16
            archive.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)


def package(version: str, target: str, binary: Path, notice_text: str, out: Path, epoch: int) -> Path:
    entries = [(binary.name, binary.read_bytes(), 0o755), ("THIRD_PARTY_NOTICES.txt", notice_text.encode("utf-8"), 0o644)]
    entries += [(name, (ROOT / name).read_bytes(), 0o644) for name in DOCUMENTS]
    entries.sort()
    path = out / archive_name(version, target)
    root = path.name.removesuffix(".zip").removesuffix(".tar.gz")
    (write_zip if path.suffix == ".zip" else write_tar)(path, root, entries, epoch)
    return path


def build_target(version: str, target: str, out: Path, epoch: int) -> Path:
    with tempfile.TemporaryDirectory(prefix="hoshiki-release-") as staging:
        binary = build(version, target, Path(staging))
        check_binary(version, target, binary)
        return package(version, target, binary, notices(version, target, binary), out, epoch)


def write_checksums(version: str, out: Path) -> Path:
    """Hash the archives, refusing a set that is not exactly one per target."""
    expected = {archive_name(version, target) for target in TARGETS}
    present = {item.name for item in out.iterdir() if item.is_file() and item.name.startswith("hoshiki_")}
    if present != expected:
        missing, unexpected = sorted(expected - present), sorted(present - expected)
        raise ReleaseError(f"release archives do not match the targets; missing {missing}, unexpected {unexpected}")
    lines = [f"{hashlib.sha256((out / name).read_bytes()).hexdigest()}  {name}\n" for name in sorted(expected)]
    path = out / "SHA256SUMS"
    path.write_bytes("".join(lines).encode("utf-8"))
    return path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    tag = commands.add_parser("checktag", help="fail unless a release tag is a semantic version")
    tag.add_argument("tag")
    targets = commands.add_parser("targets", help="list the release platforms")
    targets.add_argument("--matrix", action="store_true", help="print a GitHub Actions matrix instead")
    builder = commands.add_parser("build", help="build and pack release archives")
    builder.add_argument("--version", required=True, help="release tag, such as v1.2.3")
    builder.add_argument("--target", action="append", help="platform from `targets`; repeatable, default all")
    builder.add_argument("--out", type=Path, default=ROOT / "dist", help="output directory (default: dist)")
    builder.add_argument("--jobs", type=int, default=1, help="platforms built at once (default: 1)")
    summer = commands.add_parser("checksums", help="write SHA256SUMS after every archive is present")
    summer.add_argument("--version", required=True, help="release tag, such as v1.2.3")
    summer.add_argument("--out", type=Path, default=ROOT / "dist", help="directory holding the archives (default: dist)")
    args = parser.parse_args()
    try:
        if args.command == "checktag":
            print(check_version(args.tag))
        elif args.command == "targets":
            if args.matrix:
                print(json.dumps({"include": [{"target": target, "platform": platform(target)} for target in TARGETS]}, separators=(",", ":")))
            else:
                print("\n".join(TARGETS))
        elif args.command == "build":
            version = check_version(args.version)
            selected = args.target or list(TARGETS)
            for target in selected:
                split_target(target)
            args.out.mkdir(parents=True, exist_ok=True)
            epoch = source_epoch()
            with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.jobs)) as pool:
                for target, built in zip(selected, pool.map(lambda target: build_target(version, target, args.out, epoch), selected)):
                    print(f"{target:<16} {built.name} {built.stat().st_size / 1048576:.1f} MiB")
        else:
            path = write_checksums(check_version(args.version), args.out)
            print(path.read_text(encoding="utf-8"), end="")
    except ReleaseError as error:
        print(f"release: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
