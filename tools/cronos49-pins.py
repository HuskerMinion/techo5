#!/usr/bin/env python3
"""Print the pin line of each Echo Show 5 2nd gen 4.9 boot image: its SHA-256 at its own length (the extent
its header declares), as install-cronos618.py and echod's pinnedCronos49 pin it.

    python3 tools/cronos49-pins.py DIR                    # every techo5-boot-v<x.y.z>.img in DIR
    python3 tools/cronos49-pins.py --image v1.6.84=PATH --image v1.6.83=PATH2

One "<sha256>  <release tag>" line per image, in tag order. The images are release assets
(techo5-boot-<tag>.img, the names install-show.py flashes); this tool downloads nothing and writes nothing.
Boards other than the 2nd gen Show 5 name theirs techo5-boot-<board>-<tag>.img and are skipped.
"""
import argparse
import importlib.util
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
sys.dont_write_bytecode = True
_spec = importlib.util.spec_from_file_location('install_cronos618', os.path.join(HERE, 'install-cronos618.py'))
inst = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(inst)
NAME = re.compile(r'^techo5-boot-(v\d+\.\d+\.\d+)\.img$')


def pin_line(path):
    with open(path, 'rb') as f:
        b = f.read()
    extent = inst.parse_image(b)['extent']
    if extent > len(b):
        inst.fail('%s ends at %d bytes but is %d long' % (path, extent, len(b)))
    return inst.sha256_bytes(b[:extent])


def tag_key(tag):
    return tuple(int(x) for x in re.findall(r'\d+', tag))


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument('dir', nargs='?', help='a folder of downloaded techo5-boot-<tag>.img files')
    ap.add_argument('--image', action='append', default=[], metavar='TAG=PATH')
    a = ap.parse_args(argv)
    items = []
    if a.dir:
        for n in os.listdir(a.dir):
            m = NAME.match(n)
            if m:
                items.append((m.group(1), os.path.join(a.dir, n)))
    for spec in a.image:
        tag, sep, path = spec.partition('=')
        if not sep or not tag or not path:
            ap.error('--image wants TAG=PATH')
        items.append((tag, path))
    if not items:
        ap.error('no images: give a folder or --image TAG=PATH')
    for tag, path in sorted(items, key=lambda x: tag_key(x[0])):
        print('%s  %s' % (pin_line(path), tag))


if __name__ == '__main__':
    inst.run_main(main)
