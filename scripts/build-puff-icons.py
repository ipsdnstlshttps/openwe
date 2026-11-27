"""Build native Openwe icons from the same palette as the website favicon."""

import json
import struct
import zlib
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ICONS = ROOT / "packaging" / "icons"


def png_chunk(kind, data):
    return (
        struct.pack(">I", len(data))
        + kind
        + data
        + struct.pack(">I", zlib.crc32(kind + data))
    )


def render(rows, colors, size):
    width, height = len(rows[0]), len(rows)
    scale = max(1, size * 7 // (8 * max(width, height)))
    left = (size - width * scale) // 2
    top = (size - height * scale) // 2
    pixels = [bytearray(size * 4) for _ in range(size)]
    for y, row in enumerate(rows):
        for x, cell in enumerate(row):
            if cell == ".":
                continue
            color = colors[int(cell)] * scale
            start = (left + x * scale) * 4
            for line in pixels[top + y * scale : top + (y + 1) * scale]:
                line[start : start + len(color)] = color
    return (
        b"\x89PNG\r\n\x1a\n"
        + png_chunk(b"IHDR", struct.pack(">2I5B", size, size, 8, 6, 0, 0, 0))
        + png_chunk(b"IDAT", zlib.compress(b"".join(b"\x00" + line for line in pixels), 9))
        + png_chunk(b"IEND", b"")
    )


def write_ico(path, images):
    directory = bytearray(struct.pack("<3H", 0, 1, len(images)))
    offset = 6 + 16 * len(images)
    for size, data in images.items():
        dimension = size % 256
        directory.extend(
            struct.pack("<4B2H2I", dimension, dimension, 0, 0, 1, 32, len(data), offset)
        )
        offset += len(data)
    path.write_bytes(directory + b"".join(images.values()))


def write_icns(path, images):
    types = {16: b"icp4", 32: b"icp5", 64: b"icp6", 128: b"ic07",
             256: b"ic08", 512: b"ic09", 1024: b"ic10"}
    entries = b"".join(
        types[size] + struct.pack(">I", 8 + len(data)) + data
        for size, data in images.items() if size in types
    )
    path.write_bytes(b"icns" + struct.pack(">I", 8 + len(entries)) + entries)


def main():
    design = json.loads((ROOT / "internal/ui/puff.json").read_text(encoding="utf-8"))
    colors = [bytes.fromhex(color.lstrip("#")) + b"\xff" for color in design["palettes"]["connected"]]
    images = {size: render(design["sprite"], colors, size)
              for size in (16, 32, 48, 64, 128, 256, 512, 1024)}
    ICONS.mkdir(parents=True, exist_ok=True)
    write_ico(ICONS / "Openwe.ico", {n: data for n, data in images.items() if n <= 256})
    write_icns(ICONS / "Openwe.icns", images)


if __name__ == "__main__":
    main()
