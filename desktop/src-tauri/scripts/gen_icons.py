#!/usr/bin/env python3
"""生成桌面端占位图标（骨架用）。

只依赖标准库：PNG 用 zlib 手写，ICO 用 BMP 载荷手写。
正式图标设计定稿后，把导出的图替换 icons/ 下同名文件（尺寸须一致）；
本脚本只用于在正式图标到位前保证壳能编译和显示。

用法：python gen_icons.py
"""
import struct
import zlib
from pathlib import Path

# 品牌蓝为占位值；正式色值以原型「设计规范 · 第 2 版」为准（待确认）
BLUE = (0x25, 0x63, 0xEB)
WHITE = (0xFF, 0xFF, 0xFF)

OUT = Path(__file__).resolve().parent.parent / "icons"

# tauri.conf.json bundle.icon 引用的尺寸；icon.ico 含 32/128/256 三档
PNG_SIZES = {
    "32x32.png": 32,
    "128x128.png": 128,
    "128x128@2x.png": 256,
    "icon.png": 512,
}
ICO_SIZES = (32, 128, 256)


def pixels(size: int) -> list[bytearray]:
    """圆角方块 + 居中白色圆点的占位图，返回逐行 RGBA 像素。"""
    s = size
    radius = int(s * 0.22)
    dot_r = s * 0.18
    rows = []
    for y in range(s):
        row = bytearray()
        for x in range(s):
            # 圆角判定：四角圆心在 (radius, radius) 等
            cx = radius if x < radius else (s - 1 - radius if x >= s - radius else x)
            cy = radius if y < radius else (s - 1 - radius if y >= s - radius else y)
            in_rect = (x - cx) ** 2 + (y - cy) ** 2 <= radius**2 or (
                radius <= x < s - radius or radius <= y < s - radius
            )
            if not in_rect:
                row += b"\x00\x00\x00\x00"
                continue
            dx, dy = x - s / 2, y - s / 2
            color = WHITE if dx * dx + dy * dy <= dot_r * dot_r else BLUE
            row += bytes((color[2], color[1], color[0], 0xFF))  # BGRA
        rows.append(row)
    return rows


def write_png(path: Path, size: int) -> None:
    raw = b"".join(b"\x00" + row for row in pixels(size))

    def chunk(tag: bytes, data: bytes) -> bytes:
        return (
            struct.pack(">I", len(data))
            + tag
            + data
            + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)
        )

    png = (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", size, size, 8, 6, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(raw, 9))
        + chunk(b"IEND", b"")
    )
    path.write_bytes(png)


def write_ico(path: Path) -> None:
    images = []
    for size in ICO_SIZES:
        rows = pixels(size)
        xor = b"".join(rows)
        and_stride = (size + 31) // 32 * 4  # 1bpp 行宽按 4 字节对齐
        and_mask = b"\x00" * (and_stride * size)
        bmp = struct.pack(
            "<IiiHHIIiiII",
            40,                # biSize
            size,              # biWidth
            size * 2,          # biHeight（XOR + AND 两倍高）
            1,                 # biPlanes
            32,                # biBitCount
            0,                 # biCompression = BI_RGB
            len(xor) + len(and_mask),
            0, 0, 0, 0,
        ) + xor + and_mask
        images.append((size, bmp))

    header = struct.pack("<HHH", 0, 1, len(images))
    offset = len(header) + 16 * len(images)
    entries = b""
    body = b""
    for size, bmp in images:
        entries += struct.pack(
            "<BBBBHHII",
            size % 256,  # 0 表示 256
            size % 256,
            0, 0,
            1, 32,
            len(bmp),
            offset,
        )
        offset += len(bmp)
        body += bmp
    path.write_bytes(header + entries + body)


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    for name, size in PNG_SIZES.items():
        write_png(OUT / name, size)
        print(f"生成 {OUT / name}（{size}x{size}）")
    write_ico(OUT / "icon.ico")
    print(f"生成 {OUT / 'icon.ico'}（{', '.join(map(str, ICO_SIZES))}）")


if __name__ == "__main__":
    main()
