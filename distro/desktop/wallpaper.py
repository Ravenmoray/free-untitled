#!/usr/bin/env python3
"""Draw the desktop preview's wallpaper: soft layered waves, teal to sand.

    distro/desktop/wallpaper.py OUT.png [WIDTH HEIGHT]

Plain Python, so building the image needs nothing more.  The default
size, 2560x1600, is scaled to fit other screens.
"""
import math, struct, sys, zlib


def mix(a, b, t):
    return tuple(x + (y - x) * t for x, y in zip(a, b))


def smooth(t):
    t = min(max(t, 0.0), 1.0)
    return t * t * (3 - 2 * t)


def hexrgb(h):
    return tuple(int(h[i:i + 2], 16) for i in (1, 3, 5))


# The sky: deep teal at the top left, warm sand low on the right.
SKY = [(0.00, hexrgb("#0c2f3c")), (0.45, hexrgb("#1d6b78")),
       (0.80, hexrgb("#7fb2a8")), (1.00, hexrgb("#f1d2ad"))]
# Waves, back to front: where each crest lies (as a share of the
# height), how high it swells, how long it is (as shares of the width),
# where it starts, its colour and how much of it shows.
WAVES = [(0.52, 0.060, 1.10, 0.4, hexrgb("#bfe0d6"), 0.16),
         (0.64, 0.050, 0.80, 2.1, hexrgb("#e9f2ea"), 0.14),
         (0.76, 0.045, 1.35, 4.0, hexrgb("#f6dcc0"), 0.20),
         (0.88, 0.035, 0.95, 5.3, hexrgb("#fff4e6"), 0.22)]
# Ordered dithering hides banding in the long, soft gradients.
BAYER = [[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]]


def sky(t):
    for (t0, c0), (t1, c1) in zip(SKY, SKY[1:]):
        if t <= t1:
            return mix(c0, c1, smooth((t - t0) / (t1 - t0)))
    return SKY[-1][1]


def draw(width, height):
    # Each wave's crest line, a sum of two sines, for every column.
    crests = []
    for base, swell, length, phase, colour, alpha in WAVES:
        line = []
        for x in range(width):
            u = x / width
            y = base + swell * (math.sin(2 * math.pi * u / length + phase)
                                + 0.35 * math.sin(2 * math.pi * u / (length * 0.37) + phase * 1.7))
            line.append(y * height)
        crests.append((line, colour, alpha))
    soft = height * 0.025          # how gradual a wave's edge is
    rows = []
    for y in range(height):
        row = bytearray([0])       # PNG filter: none
        dither = BAYER[y & 3]
        for x in range(width):
            # Diagonal light: from the top left to the bottom right.
            t = 0.62 * y / height + 0.38 * x / width
            r, g, b = sky(t)
            for line, colour, alpha in crests:
                d = (y - line[x]) / soft
                if d > -1:
                    # Below a crest the water lightens, more at the crest.
                    a = alpha * smooth(d + 1) * (0.55 + 0.45 * math.exp(-max(d, 0) / 6))
                    r += (colour[0] - r) * a
                    g += (colour[1] - g) * a
                    b += (colour[2] - b) * a
            n = (dither[x & 3] - 7.5) / 16
            row += bytes((min(255, max(0, int(r + n + 0.5))),
                          min(255, max(0, int(g + n + 0.5))),
                          min(255, max(0, int(b + n + 0.5)))))
        rows.append(bytes(row))
    return b"".join(rows)


def png(path, width, height, pixels):
    def chunk(kind, data):
        return (struct.pack(">I", len(data)) + kind + data
                + struct.pack(">I", zlib.crc32(kind + data) & 0xffffffff))
    with open(path, "wb") as f:
        f.write(b"\x89PNG\r\n\x1a\n")
        f.write(chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0)))
        f.write(chunk(b"IDAT", zlib.compress(pixels, 9)))
        f.write(chunk(b"IEND", b""))


if __name__ == "__main__":
    if len(sys.argv) not in (2, 4):
        sys.exit(__doc__.strip())
    w, h = (int(sys.argv[2]), int(sys.argv[3])) if len(sys.argv) == 4 else (2560, 1600)
    png(sys.argv[1], w, h, draw(w, h))
