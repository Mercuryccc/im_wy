#!/usr/bin/env python3
"""从网页端的标志重新导出桌面端的全部图标，覆盖 ../icons。

用法：python gen_icons.py，再用浏览器打开它给出的本机地址；页面写“完成”以后脚本自己退出。

每个尺寸都由浏览器从 logo.svg 直接按大小画，不是大图缩小；这里只负责存成 PNG 和 ICO，只用标准库。
ICO 里 64 及以下存成 32 位位图、256 存成 PNG，和 Windows 自带程序的图标一样。
"""

import http.server
import struct
import zlib
from pathlib import Path

HERE = Path(__file__).resolve().parent
LOGO = HERE.parents[2] / "web/apps/client/src/assets/logo.svg"
ICONS = HERE.parent / "icons"
PNGS = {32: "32x32.png", 128: "128x128.png", 256: "128x128@2x.png", 512: "icon.png"}
ICO = (16, 20, 24, 32, 40, 48, 64, 256)
SIZES = sorted({*PNGS, *ICO})

PAGE = """<!doctype html><meta charset="utf-8"><title>导出图标</title><body>正在导出…<script>
(async () => {
  const svg = await (await fetch('/logo.svg')).text()
  for (const n of %s) {
    const doc = new DOMParser().parseFromString(svg, 'image/svg+xml')
    doc.documentElement.setAttribute('width', n)
    doc.documentElement.setAttribute('height', n)
    const img = new Image()
    img.src = URL.createObjectURL(new Blob([new XMLSerializer().serializeToString(doc)], { type: 'image/svg+xml' }))
    await img.decode()
    const c = document.createElement('canvas')
    c.width = c.height = n
    const g = c.getContext('2d')
    g.drawImage(img, 0, 0, n, n)
    await fetch('/save/' + n, { method: 'POST', body: g.getImageData(0, 0, n, n).data })
  }
  document.body.textContent = '完成'
})().catch((e) => { document.body.textContent = '没有导出：' + e })
</script>""" % SIZES


def png(n: int, rgba: bytes) -> bytes:
    def chunk(kind: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    rows = b"".join(b"\0" + rgba[y * n * 4 : (y + 1) * n * 4] for y in range(n))
    head = struct.pack(">IIBBBBB", n, n, 8, 6, 0, 0, 0)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", head) + chunk(b"IDAT", zlib.compress(rows, 9)) + chunk(b"IEND", b"")


def bitmap(n: int, rgba: bytes) -> bytes:
    """ICO 里的位图：从下往上的 BGRA，后面跟一份 1 位的透明掩码。"""
    colors, mask = bytearray(), bytearray()
    for y in reversed(range(n)):
        line = bytearray((n + 31) // 32 * 4)
        for x in range(n):
            r, g, b, a = rgba[(y * n + x) * 4 :][:4]
            colors += bytes((b, g, r, a))
            if a == 0:
                line[x // 8] |= 0x80 >> (x % 8)
        mask += line
    size = len(colors) + len(mask)
    return struct.pack("<IiiHHIIiiII", 40, n, n * 2, 1, 32, 0, size, 0, 0, 0, 0) + colors + mask


def ico(images: dict[int, bytes]) -> bytes:
    bodies = [png(n, images[n]) if n == 256 else bitmap(n, images[n]) for n in ICO]
    out, at = struct.pack("<HHH", 0, 1, len(ICO)), 6 + 16 * len(ICO)
    for n, body in zip(ICO, bodies):
        out += struct.pack("<BBBBHHII", n % 256, n % 256, 0, 0, 1, 32, len(body), at)
        at += len(body)
    return out + b"".join(bodies)


def main() -> None:
    images: dict[int, bytes] = {}

    class Handler(http.server.BaseHTTPRequestHandler):
        def reply(self, body: bytes, kind: str) -> None:
            self.send_response(200)
            self.send_header("Content-Type", kind)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self) -> None:
            if self.path == "/logo.svg":
                self.reply(LOGO.read_bytes(), "image/svg+xml")
            else:
                self.reply(PAGE.encode(), "text/html; charset=utf-8")

        def do_POST(self) -> None:
            n = int(self.path.rsplit("/", 1)[1])
            rgba = self.rfile.read(int(self.headers["Content-Length"]))
            if n in SIZES and len(rgba) == n * n * 4:
                images[n] = rgba
            self.reply(b"", "text/plain")

        def log_message(self, *_: object) -> None:
            pass

    with http.server.HTTPServer(("127.0.0.1", 0), Handler) as server:
        print(f"用浏览器打开 http://127.0.0.1:{server.server_port}/", flush=True)
        while len(images) < len(SIZES):
            server.handle_request()
    # 全部收齐才动原来的文件
    for n, name in PNGS.items():
        (ICONS / name).write_bytes(png(n, images[n]))
    (ICONS / "icon.ico").write_bytes(ico(images))
    print(f"已写入 {ICONS}")


if __name__ == "__main__":
    main()
