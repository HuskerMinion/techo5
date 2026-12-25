#!/usr/bin/env python3
"""What a module for the unit's stock kernel has to match, read from its own boot_a.

    kernel-info.py <stock boot_a image> <outdir> [<stock module.ko>...]

Writes <outdir>/config, the configuration the kernel was built with (IKCONFIG), and <outdir>/symvers.txt, the
version (CRC) of every symbol it exports, as "<crc> <symbol>" lines for ../sparrow/check-modules.py. The
stock modules, when given, say whether the versions were read right: each of theirs has to be the same.
"""
import os
import re
import struct
import sys
import zlib

KERNEL = 0xffffff0000000000  # where the kernel's addresses start
NAME = re.compile(rb'[A-Za-z_][A-Za-z0-9_.]*\0')


def image(path):
    """The arm64 kernel in a boot image, decompressed."""
    with open(path, 'rb') as f:
        boot = f.read()
    if boot[:8] != b'ANDROID!':
        raise ValueError('not a boot image')
    page, = struct.unpack_from('<I', boot, 36)
    img = zlib.decompressobj(31).decompress(boot[page:])
    if img[56:60] != b'ARMd':
        raise ValueError('not an arm64 kernel')
    return img


def config(img):
    """The kernel's own configuration."""
    at = img.index(b'IKCFG_ST') + 8
    return zlib.decompressobj(31).decompress(img[at:])


def exports(img):
    """symbol -> CRC, from the export table (address, name) and the table of CRCs that follows it."""
    words = list(struct.unpack_from('<%dQ' % (len(img) // 8), img))
    # A relocatable kernel leaves the pointers to its relocations: (where, R_AARCH64_RELATIVE, value).
    moves = {}
    for i in range(1, len(words) - 1):
        if words[i] == 0x403 and words[i - 1] >= KERNEL:
            moves[words[i - 1]] = words[i + 1]
    if len(moves) < 1000:
        raise ValueError('no relocations: not a relocatable kernel')
    base = min(moves) & ~0x1fffff | 0x80000
    for where, value in moves.items():
        off = where - base
        if 0 <= off < len(img) - 7 and off % 8 == 0:
            words[off // 8] = value

    def name(i):
        off = words[i] - base
        if words[i] < KERNEL or not 0 < off < len(img) or img[off - 1] != 0:
            return None
        m = NAME.match(img, off)
        return m.group()[:-1].decode() if m else None

    best = []
    for phase in (0, 1):
        run = []
        for i in range(phase, len(words) - 1, 2):
            n = name(i + 1)
            if n:
                run.append((i, n))
                continue
            best, run = max(best, run, key=len), []
        best = max(best, run, key=len)
    crcs = words[best[-1][0] + 2:][:len(best)]
    if len(best) < 1000 or any(c >> 32 for c in crcs):
        raise ValueError('no table of symbol versions found')
    return dict(zip((n for _, n in best), crcs))


def main(argv):
    if len(argv) < 3:
        sys.exit(__doc__)
    sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'sparrow'))
    from importlib import import_module
    module = import_module('check-modules').module
    img = image(argv[1])
    versions = exports(img)
    for path in argv[3:]:
        wrong = [s for s, c in module(path)[1].items() if versions.get(s) != c]
        if wrong:
            sys.exit('kernel-info: %s was not built for this kernel, or the versions were misread: %s'
                     % (path, ' '.join(sorted(wrong)[:5])))
    os.makedirs(argv[2], exist_ok=True)
    with open(os.path.join(argv[2], 'config'), 'wb') as f:
        f.write(config(img))
    with open(os.path.join(argv[2], 'symvers.txt'), 'w') as f:
        f.writelines('%08x %s\n' % (c, s) for s, c in sorted(versions.items()))
    print('kernel-info: %d symbol versions, checked against %d stock modules' % (len(versions), len(argv) - 3))


if __name__ == '__main__':
    main(sys.argv)
