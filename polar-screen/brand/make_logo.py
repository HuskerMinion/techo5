"""Draws the Polar logo: the bear from polar-bear.svg over the word POLAR, on black.

    python polar-screen/brand/make_logo.py <output folder>

The bear is "Polar Bear 3" by Icooon Mono, public domain (svgrepo.com/svg/481536/polar-bear-3). Its
disc is painted white, so the bear itself is the black shape cut out of it.

Writes:
  polar-logo.png       the logo for documents
  polar-splash.png     330 x 276, what the daemon shows while it starts
  polar-wordmark.png   315 x 170, what the bootloader shows (see tools/install-show.py)
"""
import math
import re
import sys
from pathlib import Path

from PIL import Image, ImageChops, ImageDraw

BRAND = Path(__file__).parent
BLACK = (0, 0, 0)
WHITE = (237, 237, 237)
SUPERSAMPLE = 4
# The bear's disc fills a 512 x 512 box; its top is at y = 24 and its sides at x = 0 and 512.
MARK_TOP, MARK_WIDTH, MARK_HEIGHT = 24, 512, 464


def curve(p0, p1, p2, p3, steps=32):
    for i in range(1, steps + 1):
        t = i / steps
        u = 1 - t
        yield tuple(u**3 * p0[k] + 3 * u * u * t * p1[k] + 3 * u * t * t * p2[k] + t**3 * p3[k] for k in (0, 1))


def subpaths(d):
    """An SVG path's outlines as lists of points. Knows the commands this file uses."""
    tokens = re.findall(r"[A-Za-z]|-?(?:\d*\.\d+|\d+)(?:e-?\d+)?", d)
    outlines, points = [], []
    at = start = (0.0, 0.0)
    control = None
    command, i = "", 0

    def take(count):
        nonlocal i
        values = [float(v) for v in tokens[i:i + count]]
        i += count
        return values

    def to(x, y):
        return (at[0] + x, at[1] + y) if command.islower() else (x, y)

    while i < len(tokens):
        if tokens[i].isalpha():
            command, i = tokens[i], i + 1
        kind = command.upper()
        if kind == "Z":
            at, control = start, None
            if points:
                outlines.append(points)
            points = []
            continue
        if kind == "M":
            at = start = to(*take(2))
            points = [at]
            command = "l" if command == "m" else "L"
            control = None
            continue
        if not points:
            points = [at]
        if kind in "CS":
            if kind == "C":
                first = to(*take(2))
            else:
                first = (2 * at[0] - control[0], 2 * at[1] - control[1]) if control else at
            control, end = to(*take(2)), to(*take(2))
            points.extend(curve(at, first, control, end))
            at = end
            continue
        if kind == "L":
            at = to(*take(2))
        elif kind == "H":
            x = take(1)[0]
            at = (at[0] + x if command.islower() else x, at[1])
        elif kind == "V":
            y = take(1)[0]
            at = (at[0], at[1] + y if command.islower() else y)
        else:
            raise ValueError(f"path command {command!r} is not handled")
        control = None
        points.append(at)
    if points:
        outlines.append(points)
    return outlines


def mark(width):
    """The bear's disc as a mask, `width` pixels wide."""
    scale = width * SUPERSAMPLE / MARK_WIDTH
    size = (width * SUPERSAMPLE, round(MARK_HEIGHT * scale))
    mask = Image.new("1", size, 0)
    for d in re.findall(r'\sd="([^"]+)"', (BRAND / "polar-bear.svg").read_text(encoding="utf-8")):
        for outline in subpaths(d):
            layer = Image.new("1", size, 0)
            ImageDraw.Draw(layer).polygon([(x * scale, (y - MARK_TOP) * scale) for x, y in outline], fill=1)
            mask = ImageChops.logical_xor(mask, layer)
    return mask.convert("L").resize((width, round(size[1] / SUPERSAMPLE)), Image.Resampling.LANCZOS)


def arc(cx, cy, rx, ry, start, end):
    angles = (math.radians(start + (end - start) * i / 80) for i in range(81))
    return [(cx + rx * math.cos(a), cy + ry * math.sin(a)) for a in angles]


# POLAR in single round-ended strokes, on a cap height of 100: each letter's width and strokes.
LETTERS = [
    (66, [[(0, 100), (0, 0), (38, 0)], arc(38, 28, 28, 28, -90, 90), [(38, 56), (0, 56)]]),              # P
    (100, [arc(50, 50, 50, 50, 0, 360)]),                                                               # O
    (56, [[(0, 0), (0, 100), (56, 100)]]),                                                              # L
    (86, [[(0, 100), (43, 0), (86, 100)], [(18, 66), (68, 66)]]),                                       # A
    (66, [[(0, 100), (0, 0), (38, 0)], arc(38, 28, 28, 28, -90, 90), [(38, 56), (0, 56)],
          [(32, 56), (66, 100)]]),                                                                      # R
]
STROKE, TRACKING = 14, 46


def word(width):
    """The word as a mask, `width` pixels wide."""
    natural = sum(w for w, _ in LETTERS) + TRACKING * (len(LETTERS) - 1) + STROKE
    scale = width * SUPERSAMPLE / natural
    mask = Image.new("L", (width * SUPERSAMPLE, math.ceil((100 + STROKE) * scale)), 0)
    draw = ImageDraw.Draw(mask)
    radius = STROKE * scale / 2
    x = STROKE / 2
    for letter_width, strokes in LETTERS:
        for points in strokes:
            placed = [((x + px) * scale, (STROKE / 2 + py) * scale) for px, py in points]
            for a, b in zip(placed, placed[1:]):
                steps = max(1, math.ceil(math.dist(a, b) / (radius / 8)))
                for i in range(steps + 1):
                    cx, cy = (a[k] + (b[k] - a[k]) * i / steps for k in (0, 1))
                    draw.ellipse((cx - radius, cy - radius, cx + radius, cy + radius), fill=255)
        x += letter_width + TRACKING
    return mask.resize((width, round(mask.height / SUPERSAMPLE)), Image.Resampling.LANCZOS)


def logo(size, mark_width, word_width, gap, ground=BLACK):
    """The bear over the word, centred in a picture of `size`."""
    bear, name = mark(mark_width), word(word_width)
    picture = Image.new("RGB", size, ground)
    top = (size[1] - bear.height - gap - name.height) // 2
    for mask, y in ((bear, top), (name, top + bear.height + gap)):
        picture.paste(WHITE, ((size[0] - mask.width) // 2, y), mask)
    return picture, top


def main(out):
    out.mkdir(parents=True, exist_ok=True)
    logo((640, 640), 360, 380, 56)[0].save(out / "polar-logo.png")
    logo((315, 170), 128, 170, 14)[0].save(out / "polar-wordmark.png")

    splash, top = logo((330, 276), 190, 200, 28)
    # Black inside the disc, so the daemon's arcs do not show through the bear; clear everywhere else.
    alpha = splash.convert("L").point(lambda v: min(255, round(v * 255 / WHITE[0])))
    disc = Image.new("L", splash.size, 0)
    ImageDraw.Draw(disc).ellipse((72, top + 2, 258, top + 168), fill=255)
    solid = ImageChops.lighter(alpha, disc)
    splash.putalpha(solid)
    splash.save(out / "polar-splash.png")
    print(f"disc centre in the splash: x=165 y={top + mark(190).height // 2}")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
