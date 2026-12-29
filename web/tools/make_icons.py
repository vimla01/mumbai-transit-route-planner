#!/usr/bin/env python3
"""Draw the app icons into web/public/.

    python3 web/tools/make_icons.py

WHY A SCRIPT AND NOT CHECKED-IN ART: a PNG in a repo is a fact nobody can
check. If the accent colour changes, or an icon size is added, this regenerates
every file from one description instead of leaving a set of images that slowly
stop matching the app.

The mark is a transit-diagram line: a vertical stroke with three station dots,
which is what a Mumbai local line looks like on every map in the city. It is
drawn at 8x and downsampled, because Pillow has no anti-aliased circle.

Maskable icons get a much smaller mark. Android may crop a maskable icon to a
circle, a squircle or a rounded square depending on the launcher, and only the
middle 80% -- the "safe zone" -- is guaranteed to survive. Drawing the same
mark at the same size for both purposes is the usual way maskable icons end up
with their edges shaved off.
"""

from __future__ import annotations

import pathlib
import sys

try:
    from PIL import Image, ImageDraw
except ImportError:  # pragma: no cover - the script is not part of the build
    sys.exit("this needs Pillow: pip install pillow")

HERE = pathlib.Path(__file__).resolve().parent
PUBLIC = HERE.parent / "public"

ACCENT = (31, 111, 235)      # --accent in src/index.css
INK = (255, 255, 255)        # the line and the dots
SS = 8                       # supersampling factor


def draw(size: int, *, safe: float = 1.0, background=ACCENT) -> Image.Image:
    """One icon. `safe` shrinks the mark to survive maskable cropping."""
    big = size * SS
    img = Image.new("RGB", (big, big), background)
    d = ImageDraw.Draw(img)

    cx = big / 2
    # Proportions matter more than they look. The dots need to be clearly
    # wider than the stroke or the mark reads as a dumbbell, and the line
    # needs enough length between them to read as a route rather than a join.
    # 0.64 leaves ~8.5% clear on each side. iOS rounds the corners of the
    # touch icon and Android launchers trim the edges of a plain one, so a
    # mark that reaches the edge loses its terminus dots on some devices.
    span = big * 0.64 * safe          # how much of the height the line covers
    top, bottom = cx - span / 2, cx + span / 2
    stroke = big * 0.062 * safe
    radius = big * 0.105 * safe

    # The line, drawn first so the dots sit on top of it.
    d.line([(cx, top), (cx, bottom)], fill=INK, width=int(stroke))

    # Three stations: the two termini and an interchange in the middle.
    for y in (top, cx, bottom):
        d.ellipse([cx - radius, y - radius, cx + radius, y + radius], fill=INK)
    # The middle one is an interchange, so it is hollow.
    inner = radius - stroke * 0.55
    d.ellipse([cx - inner, cx - inner, cx + inner, cx + inner], fill=background)

    return img.resize((size, size), Image.LANCZOS)


ICONS = [
    # (filename, size, safe-zone scale)
    ("icon-192.png", 192, 1.0),
    ("icon-512.png", 512, 1.0),
    # 0.68 keeps the mark inside the middle 80% with room to spare.
    ("icon-maskable-512.png", 512, 0.68),
    # iOS ignores the manifest and uses this. It also composites onto a white
    # home screen with no transparency, so it is drawn opaque like the rest.
    ("apple-touch-icon.png", 180, 1.0),
    ("favicon-32.png", 32, 1.0),
]


def main() -> int:
    PUBLIC.mkdir(parents=True, exist_ok=True)
    for name, size, safe in ICONS:
        img = draw(size, safe=safe)
        img.save(PUBLIC / name, "PNG", optimize=True)
        print(f"  {name:28} {size}x{size}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
