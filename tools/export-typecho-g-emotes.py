#!/usr/bin/env python3
"""Export the verified Typecho G picker into a bounded portable image bundle.

Reads named members without extracting a tar archive. No PHP/JavaScript or SQL
is executed. Only safe local PNG files referenced by the picker are included.
"""
import argparse
from collections import Counter
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
import struct
import sys
import tarfile
from urllib.parse import quote_plus
import zlib


# Member paths below the G theme root inside the site archive.
PICKER = "components/OwO.php"
RESOLVER = "libs/G.class.php"
PACKS = {
    "tieba": ("tieba", "贴吧", "paopao"),
    "goutou": ("goutou", "狗头", "paopao"),
    "yuanshen": ("ys", "原神", "ys"),
    "xhl": ("xiaohuanglian", "小黄脸", "xiaohuanglian"),
}
MAX_IMAGE_BYTES = 512 * 1024
MAX_SOURCE_BYTES = 4 * 1024 * 1024


def png_dimensions(data):
    if not data.startswith(b"\x89PNG\r\n\x1a\n") or len(data) > MAX_IMAGE_BYTES:
        raise ValueError("Invalid or oversized PNG")
    offset, header, palette, compressed, ended = 8, None, None, [], False
    chunks = 0
    while offset < len(data):
        chunks += 1
        if chunks > 4096 or offset + 12 > len(data):
            raise ValueError("Invalid PNG chunk bounds")
        length = struct.unpack(">I", data[offset:offset + 4])[0]
        end = offset + 12 + length
        if end > len(data):
            raise ValueError("Truncated PNG chunk")
        kind = data[offset + 4:offset + 8]
        payload = data[offset + 8:end - 4]
        crc = struct.unpack(">I", data[end - 4:end])[0]
        if zlib.crc32(kind + payload) & 0xffffffff != crc:
            raise ValueError("PNG CRC mismatch")
        if header is None and kind != b"IHDR":
            raise ValueError("PNG header must be first")
        if kind == b"IHDR":
            if header is not None or length != 13:
                raise ValueError("Invalid PNG header")
            header = struct.unpack(">IIBBBBB", payload)
        elif kind == b"PLTE":
            palette = payload
        elif kind == b"IDAT":
            compressed.append(payload)
        elif kind == b"IEND":
            if length or end != len(data):
                raise ValueError("PNG trailer is not empty")
            ended = True
            break
        offset = end
    if not ended or header is None or not compressed:
        raise ValueError("Incomplete PNG")
    width, height, bits, color, compression, filtering, interlace = header
    allowed = {0: {1, 2, 4, 8, 16}, 2: {8, 16}, 3: {1, 2, 4, 8}, 4: {8, 16}, 6: {8, 16}}
    channels = {0: 1, 2: 3, 3: 1, 4: 2, 6: 4}
    if not (0 < width <= 512 and 0 < height <= 512) or bits not in allowed.get(color, set()):
        raise ValueError("Unsupported PNG dimensions or color mode")
    if compression or filtering or interlace not in (0, 1):
        raise ValueError("Unsupported PNG encoding")
    if color == 3 and (not palette or len(palette) % 3 or len(palette) > 768):
        raise ValueError("Invalid PNG palette")
    passes = [(0, 0, 1, 1)] if interlace == 0 else [(0, 0, 8, 8), (4, 0, 8, 8), (0, 4, 4, 8), (2, 0, 4, 4), (0, 2, 2, 4), (1, 0, 2, 2), (0, 1, 1, 2)]
    rows = []
    for x, y, dx, dy in passes:
        pw, ph = max(0, (width - x + dx - 1) // dx), max(0, (height - y + dy - 1) // dy)
        if pw and ph:
            rows.extend([(pw * channels[color] * bits + 7) // 8] * ph)
    expected = sum(length + 1 for length in rows)
    inflater = zlib.decompressobj()
    raw = inflater.decompress(b"".join(compressed), expected + 1)
    if len(raw) != expected or not inflater.eof or inflater.unconsumed_tail or inflater.unused_data:
        raise ValueError("PNG scanline bounds mismatch")
    offset = 0
    for length in rows:
        if raw[offset] > 4:
            raise ValueError("Invalid PNG row filter")
        offset += length + 1
    return width, height


def safe_member(bundle, members, name, limit):
    path = PurePosixPath(name)
    if path.is_absolute() or ".." in path.parts or name not in members:
        raise ValueError("Missing or unsafe source member")
    item = members[name]
    if not item.isfile() or item.size < 1 or item.size > limit:
        raise ValueError("Source member exceeds bounds")
    with bundle.extractfile(item) as source:
        data = source.read(limit + 1)
    if len(data) != item.size:
        raise ValueError("Source member size mismatch")
    return data


def theme_root(members, requested=None):
    """Return the archive path of the G theme, ending with a slash.

    Without an explicit root, the archive must contain exactly one installed
    G theme (any member ending in usr/themes/G/components/OwO.php).
    """
    if requested:
        root = requested.strip("/") + "/"
        if root + PICKER not in members:
            raise ValueError("The given theme root does not contain the G picker")
        return root
    suffix = "usr/themes/G/" + PICKER
    roots = sorted(name[:-len(PICKER)] for name in members if name == suffix or name.endswith("/" + suffix))
    if len(roots) != 1:
        raise ValueError("Found %d G themes in the archive; pass --theme-root" % len(roots))
    return roots[0]


def export(archive, output, requested_root=None):
    if output.exists() and any(output.iterdir()):
        raise ValueError("Output directory must be empty")
    with tarfile.open(archive, "r:gz") as bundle:
        members = {}
        for item in bundle.getmembers():
            if len(members) >= 100000 or item.name in members:
                raise ValueError("Ambiguous or oversized archive inventory")
            members[item.name] = item
        theme = theme_root(members, requested_root)
        picker = safe_member(bundle, members, theme + PICKER, MAX_SOURCE_BYTES).decode("utf-8")
        resolver = safe_member(bundle, members, theme + RESOLVER, MAX_SOURCE_BYTES).decode("utf-8")
        if "static/img/bq/paopao" not in resolver or "urlencode($matches[2])" not in resolver:
            raise ValueError("Unrecognized G token resolver")
        headings = [(m.start(), m[1], m[2]) for m in re.finditer(r'<h4 id="([^"]+)">([^<]+)</h4>', picker)]
        packs = {key: {"id": value[0], "name": value[1], "items": []} for key, value in PACKS.items()}
        seen, payloads, missing, duplicate = set(), {}, Counter(), 0
        dimensions = []
        for match in re.finditer(r"Smilies\.grin\('([^']+)'\)", picker):
            token = match[1]
            section = next(((key, label) for pos, key, label in reversed(headings) if pos < match.start()), None)
            if section is None or section[0] not in PACKS:
                missing["unrecognized_picker_section"] += 1
                continue
            key, label = section
            pack_id, expected_label, category = PACKS[key]
            if label != expected_label:
                raise ValueError("Source picker label changed")
            if token in seen:
                duplicate += 1
                continue
            seen.add(token)
            direct = re.fullmatch(r"@\(([A-Za-z0-9_-]{1,80})\)", token)
            categorized = re.fullmatch(r"::([^:]+):([^:]+)::", token)
            if direct and category == "paopao":
                item_label, filename = direct[1], direct[1] + ".png"
            elif categorized and categorized[1] == category:
                item_label = categorized[2]
                filename = quote_plus(item_label, safe="").replace("%", "") + ".png"
            else:
                missing["unverified_or_remote_token"] += 1
                continue
            if len(item_label) > 80 or len(token) > 240 or "/" in filename or "\\" in filename:
                raise ValueError("Invalid picker token")
            member = theme + "static/img/bq/" + category + "/" + filename
            if member not in members:
                missing["missing_local_image"] += 1
                continue
            data = safe_member(bundle, members, member, MAX_IMAGE_BYTES)
            dimensions.append(png_dimensions(data))
            relative = pack_id + "/" + filename
            payloads[relative] = data
            packs[key]["items"].append({"token": token, "label": item_label, "file": relative,
                                        "size": len(data), "sha256": hashlib.sha256(data).hexdigest()})
        manifest = {"version": 1, "packs": [pack for pack in packs.values() if pack["items"]]}
        if sum(len(pack["items"]) for pack in manifest["packs"]) > 1024:
            raise ValueError("Picker exceeds item bound")
        output.mkdir(parents=True, exist_ok=True)
        for name, data in payloads.items():
            target = output / name
            target.parent.mkdir(exist_ok=True)
            target.write_bytes(data)
        (output / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")
        available_images = sum(name.startswith(theme + "static/img/bq/") and name.endswith(".png") for name in members)
        report = {"source_archive": str(archive), "picker_member": theme + PICKER,
                  "resolver_member": theme + RESOLVER, "packs": {p["id"]: len(p["items"]) for p in manifest["packs"]},
                  "items": sum(len(p["items"]) for p in manifest["packs"]), "bytes": sum(map(len, payloads.values())),
                  "missing": dict(missing), "duplicate_tokens": duplicate,
                  "source_image_files": available_images, "unreferenced_local_images": available_images - len(payloads),
                  "maximum_width": max(w for w, h in dimensions), "maximum_height": max(h for w, h in dimensions),
                  "maximum_file_bytes": max(map(len, payloads.values())), "source_png_bytes_preserved": True,
                  "remote_only_aru": "#(...) has only a remote CDN resolver and is not in the verified local picker"}
        (output / "report.json").write_text(json.dumps(report, ensure_ascii=True, indent=2) + "\n", encoding="utf-8", newline="\n")
        return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--theme-root", help="archive path of the G theme directory; detected when the archive holds exactly one")
    args = parser.parse_args()
    try:
        print(json.dumps(export(args.archive, args.output, args.theme_root), ensure_ascii=True))
    except (OSError, tarfile.TarError, UnicodeError, zlib.error) as error:
        print("Export failed: " + type(error).__name__, file=sys.stderr)
        raise SystemExit(1)
    except ValueError as error:
        # The remaining ValueError messages are fixed text without archive data.
        print("Export failed: " + str(error), file=sys.stderr)
        raise SystemExit(1)
