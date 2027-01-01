#!/usr/bin/env python3
"""vbmeta-linear.py: the display's vbmeta_a with its dm-verity table swapped for a linear, writable one.

usage: vbmeta-linear.py <vbmeta_a.img> <out.img>

Lenovo's vbmeta_a puts `dm="1 vroot none ro 1,0 <sectors> verity ..." root=/dev/dm-0` on the kernel
command line. This writes a copy where that line is

    dm="1 vroot none rw 1,0 <sectors> linear PARTUUID=$(ANDROID_SYSTEM_PARTUUID) 0" root=/dev/dm-0 techo5.board=ivy

padded with spaces to the old length, so no size or offset in the file changes and the flags stay 0.
The kernel then maps system_a whole and writable as dm-0, its root, with no hash tree: system_a
becomes the slot store (README.md). The `techo5.board=ivy` token appears on /proc/cmdline, which is
how echod's layout package tells this unit from the Smart Clock (both report the SoC compatible
"mediatek,mt8167" and name no panel): layout/ivy.go honors it over the compatible-based guess. The
signature no longer matches, which the unlocked bootloader accepts, as it does for any modified
vbmeta. Run once, by the installer; updates never touch vbmeta.
"""
import re
import struct
import sys

NEW = ('dm="1 vroot none rw 1,0 {n} linear PARTUUID=$(ANDROID_SYSTEM_PARTUUID) 0" root=/dev/dm-0'
       ' techo5.board=ivy')


def main(src, dst):
    with open(src, "rb") as f:
        d = bytearray(f.read())
    if d[:4] != b"AVB0":
        sys.exit(f"{src} is not a vbmeta image")
    flags = struct.unpack_from(">I", d, 120)[0]
    if flags:
        sys.exit(f"{src} has flags {flags}; this wants the stock vbmeta (flags 0)")
    auth = struct.unpack_from(">Q", d, 12)[0]
    doff, dsize = struct.unpack_from(">QQ", d, 96)
    p = 256 + auth + doff
    end = p + dsize
    while p < end:
        tag, nb = struct.unpack_from(">QQ", d, p)
        if tag == 3:  # kernel command line descriptor
            fl, ln = struct.unpack_from(">II", d, p + 16)
            line = d[p + 24:p + 24 + ln].decode()
            m = re.match(r'dm="1 vroot none (ro|rw) 1,0 (\d+) (verity|linear) ', line)
            if m and line.rstrip().endswith("root=/dev/dm-0"):
                if m.group(3) == "linear":
                    sys.exit(f"{src} already has the linear table")
                new = NEW.format(n=m.group(2))
                if len(new) > ln:
                    sys.exit("the linear line is longer than the stock one")
                d[p + 24:p + 24 + ln] = new.ljust(ln).encode()
                with open(dst, "wb") as f:
                    f.write(d)
                print(f"{dst}: {new}")
                return
        p += 16 + nb
    sys.exit(f"no dm-verity command line in {src}")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2])
