#!/usr/bin/env python3
"""oem-tables.py: the speaker amplifier and microphone ADC tables from Lenovo's OEM app, as the files
the sparrow /init plays with i2cseq.

usage: oem-tables.py <app.apk> <outdir>

<app.apk> is the unit's own OEM app, /app/com.google.android.things.sparrow.oem/app.apk on its oem_a
partition (stock, never written by TECHO5). The tables are static short[][] fields of class
com.google.android.things.sparrow.oemcustom.Lenovo, filled in its static initializer: each row is a
new short[2] filled by fill-array-data and stored with aput-object, each table ends in sput-object.
This walks that initializer in classes.dex with the standard library only.

Writes <outdir>/amp_hiz.bin, amp_init.bin and mic_init.bin: one (register, value) byte pair per write,
in the order the app writes them, and prints the counts (11, 1666 and 46 on the units seen so far).
It stops if a table is missing, a row is not a pair or a value does not fit a byte, or the initializer
holds an instruction this walk does not know (the app is then not the one this was written for).
"""
import os
import struct
import sys
import zipfile

CLASS = "Lcom/google/android/things/sparrow/oemcustom/Lenovo;"
TABLES = {"AMPLIFIER_HIZ_STATE": "amp_hiz.bin", "AMP_INIT": "amp_init.bin", "MIC_ADC_INIT": "mic_init.bin"}

# Width in 16-bit code units of the instructions the initializer uses (Dalvik formats).
WIDTH = {
    0x00: 1,  # nop (a payload is told apart by its ident)
    0x0C: 1,  # move-result-object
    0x0E: 1,  # return-void
    0x12: 1,  # const/4
    0x13: 2,  # const/16
    0x14: 3,  # const
    0x1A: 2,  # const-string
    0x1C: 2,  # const-class
    0x22: 2,  # new-instance
    0x23: 2,  # new-array
    0x26: 3,  # fill-array-data
    0x4D: 2,  # aput-object
    0x69: 2,  # sput-object
    0x6E: 3,  # invoke-virtual
    0x70: 3,  # invoke-direct
    0x71: 3,  # invoke-static
}


def uleb(b, o):
    v = s = 0
    while True:
        x = b[o]
        o += 1
        v |= (x & 0x7F) << s
        if x < 0x80:
            return v, o
        s += 7


class Dex:
    def __init__(self, b):
        if b[:4] != b"dex\n":
            raise ValueError("not a dex file")
        self.b = b
        u = lambda off: struct.unpack_from("<I", b, off)[0]
        self.str_n, self.str_off = u(0x38), u(0x3C)
        self.type_n, self.type_off = u(0x40), u(0x44)
        self.field_n, self.field_off = u(0x50), u(0x54)
        self.meth_n, self.meth_off = u(0x58), u(0x5C)
        self.cls_n, self.cls_off = u(0x60), u(0x64)

    def string(self, i):
        off = struct.unpack_from("<I", self.b, self.str_off + 4 * i)[0]
        _, off = uleb(self.b, off)
        end = self.b.index(b"\0", off)
        return self.b[off:end].decode("utf-8", "replace")

    def type(self, i):
        return self.string(struct.unpack_from("<I", self.b, self.type_off + 4 * i)[0])

    def field(self, i):
        cls, typ, name = struct.unpack_from("<HHI", self.b, self.field_off + 8 * i)
        return self.type(cls), self.type(typ), self.string(name)

    def method_name(self, i):
        return self.string(struct.unpack_from("<HHI", self.b, self.meth_off + 8 * i)[2])

    def clinit(self, cls):
        for k in range(self.cls_n):
            c = self.cls_off + 32 * k
            if self.type(struct.unpack_from("<I", self.b, c)[0]) != cls:
                continue
            data = struct.unpack_from("<I", self.b, c + 24)[0]
            if not data:
                break
            o = data
            sf, o = uleb(self.b, o)
            inf, o = uleb(self.b, o)
            dm, o = uleb(self.b, o)
            vm, o = uleb(self.b, o)
            for _ in range(sf + inf):
                _, o = uleb(self.b, o)
                _, o = uleb(self.b, o)
            idx = 0
            for _ in range(dm):
                d, o = uleb(self.b, o)
                idx += d
                _, o = uleb(self.b, o)
                code, o = uleb(self.b, o)
                if self.method_name(idx) == "<clinit>":
                    n = struct.unpack_from("<I", self.b, code + 12)[0]
                    return [struct.unpack_from("<H", self.b, code + 16 + 2 * j)[0] for j in range(n)]
            break
        raise ValueError(f"no static initializer for {cls}")


def tables(dex):
    insns = dex.clinit(CLASS)
    out, rows, pc = {}, [], 0
    while pc < len(insns):
        w = insns[pc]
        op = w & 0xFF
        if op == 0x00 and w in (0x0100, 0x0200, 0x0300):
            if w == 0x0300:  # fill-array-data-payload: ident, width, size (u32), data
                width = insns[pc + 1]
                size = insns[pc + 2] | insns[pc + 3] << 16
                pc += 4 + (size * width + 1) // 2
            elif w == 0x0100:  # packed-switch-payload
                pc += insns[pc + 1] * 2 + 4
            else:  # sparse-switch-payload
                pc += insns[pc + 1] * 4 + 2
            continue
        if op not in WIDTH:
            raise ValueError(f"unknown instruction 0x{op:02x} at {pc} in {CLASS}.<clinit>")
        if op == 0x26:  # fill-array-data vAA, +offset (to its payload)
            target = pc + (insns[pc + 1] | insns[pc + 2] << 16)
            if target >= 1 << 31:
                target -= 1 << 32
            if insns[target] != 0x0300:
                raise ValueError(f"fill-array-data at {pc} points at no payload")
            width = insns[target + 1]
            size = insns[target + 2] | insns[target + 3] << 16
            raw = struct.pack(f"<{(size * width + 1) // 2}H", *insns[target + 4:target + 4 + (size * width + 1) // 2])
            if width != 2:
                raise ValueError(f"fill-array-data at {pc}: element width {width}, not a short[]")
            rows.append(list(struct.unpack_from(f"<{size}h", raw)))
        elif op == 0x69:  # sput-object vAA, field@BBBB
            cls, typ, name = dex.field(insns[pc + 1])
            if cls == CLASS and typ == "[[S":
                out[name] = rows
            rows = []
        pc += WIDTH[op]
    return out


def main(apk, outdir):
    with zipfile.ZipFile(apk) as z:
        dex = Dex(z.read("classes.dex"))
    found = tables(dex)
    os.makedirs(outdir, exist_ok=True)
    for name, fn in TABLES.items():
        if name not in found:
            sys.exit(f"{name} not in {apk} (found: {', '.join(sorted(found)) or 'none'})")
        data = bytearray()
        for i, pair in enumerate(found[name]):
            if len(pair) != 2 or not all(0 <= v <= 0xFF for v in pair):
                sys.exit(f"{name}[{i}] is not a (register, value) byte pair: {pair}")
            data += bytes(pair)
        with open(os.path.join(outdir, fn), "wb") as f:
            f.write(data)
        print(f"{fn}: {len(data) // 2} writes")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], sys.argv[2])
