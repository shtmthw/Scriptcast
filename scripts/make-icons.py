#!/usr/bin/env python3
"""Render assets/icon.svg into assets/AppIcon.icns (macOS) and
assets/icon-256.png (Linux fallback). Needs PySide6. Run from the repo root:

    python3 scripts/make-icons.py
"""
import os
import struct
import sys

os.environ.setdefault("QT_QPA_PLATFORM", "offscreen")

from PySide6.QtCore import QBuffer, QByteArray, QIODevice, Qt
from PySide6.QtGui import QGuiApplication, QImage, QPainter
from PySide6.QtSvg import QSvgRenderer

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SVG = os.path.join(ROOT, "assets", "icon.svg")

# ICNS entry types holding PNG data, by pixel size.
TYPES = [
    (b"icp4", 16), (b"icp5", 32), (b"ic11", 32), (b"icp6", 64), (b"ic12", 64),
    (b"ic07", 128), (b"ic08", 256), (b"ic13", 256), (b"ic09", 512),
    (b"ic14", 512), (b"ic10", 1024),
]


def render(renderer, size):
    img = QImage(size, size, QImage.Format_ARGB32)
    img.fill(Qt.transparent)
    p = QPainter(img)
    p.setRenderHint(QPainter.Antialiasing)
    p.setRenderHint(QPainter.SmoothPixmapTransform)
    renderer.render(p)
    p.end()
    return img


def png_bytes(img):
    ba = QByteArray()
    buf = QBuffer(ba)
    buf.open(QIODevice.WriteOnly)
    img.save(buf, "PNG")
    return bytes(ba)


def main():
    QGuiApplication(sys.argv)
    r = QSvgRenderer(SVG)
    if not r.isValid():
        sys.exit("cannot read " + SVG)
    cache = {}
    body = b""
    for kind, size in TYPES:
        if size not in cache:
            cache[size] = png_bytes(render(r, size))
        data = cache[size]
        body += kind + struct.pack(">I", len(data) + 8) + data
    icns = b"icns" + struct.pack(">I", len(body) + 8) + body
    with open(os.path.join(ROOT, "assets", "AppIcon.icns"), "wb") as f:
        f.write(icns)
    render(r, 256).save(os.path.join(ROOT, "assets", "icon-256.png"), "PNG")
    print("wrote assets/AppIcon.icns (%d bytes) and assets/icon-256.png" % len(icns))


if __name__ == "__main__":
    main()
