#!/usr/bin/env python3
"""Verify that standalone source and binaries use reviewed public modules."""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, help="also inspect a compiled executable")
    args = parser.parse_args()
    allowed = set(json.loads((ROOT / "tools/public-modules.json").read_text(encoding="utf-8-sig")))
    environment = dict(os.environ, GOWORK="off")
    result = subprocess.check_output(["go", "list", "-m", "-f", "{{.Path}}", "all"], cwd=ROOT, env=environment)
    unexpected = set(result.decode("utf-8").splitlines()) - allowed
    if args.binary:
        metadata = subprocess.check_output(["go", "version", "-m", str(args.binary)], env=environment)
        for line in metadata.decode("utf-8").splitlines():
            words = line.split()
            if len(words) > 1 and words[0] in ("dep", "mod") and words[1] not in allowed:
                unexpected.add(words[1])
    if unexpected:
        print("Unreviewed modules are present in the standalone build:", file=sys.stderr)
        for module in sorted(unexpected):
            print("- " + module, file=sys.stderr)
        return 1
    print("Standalone public module boundary passed" + ("; executable checked" if args.binary else ""))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
