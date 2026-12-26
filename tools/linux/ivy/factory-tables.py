#!/usr/bin/env python3
"""factory-tables.py: the setup tables of the microphone converter and the speaker amplifier from Lenovo's
factory test app, as the files TECHO5 plays to them on the Smart Display 7 (echod's mic/ivy_adc.go and
speaker/ivy_amp.go).

usage: factory-tables.py <FactoryKit-debug.vdex> <outdir>

The app is the unit's own, on its stock system_a: /system/app/FactoryKit-debug/oat/arm/. Its code is in
the .vdex; the .apk has none. The tables are static short[][] fields of class
com.yha.factory.domain.Lenovo, filled in its static initializer: each row a short[2] filled by
fill-array-data and stored with aput-object. This walks that initializer with the standard library only,
and stops at anything it does not know. It writes mic_init.bin, amp_hiz.bin and amp_init.bin, one
(register, value) byte pair per row, in order, and prints the counts (43, 28 and 1667 on the unit seen so
far). The tables are Lenovo's: never commit or publish them.
"""
import os
import struct
import sys

CLASS = "Lcom/yha/factory/domain/Lenovo;"
TABLES = {"MIC_ADC_INIT": "mic_init.bin", "AMPLIFIER_HIZ_STATE": "amp_hiz.bin", "AMP_INIT": "amp_init.bin"}
# Width in 16-bit code units of the instructions the initializer uses (Dalvik formats).
WIDTH = {0x00: 1, 0x01: 1, 0x02: 2, 0x07: 1, 0x08: 2, 0x0E: 1, 0x12: 1, 0x13: 2, 0x14: 3, 0x1A: 2, 0x1C: 2,
         0x22: 2, 0x23: 2, 0x26: 3, 0x4D: 2, 0x67: 2, 0x69: 2}


def die(msg):
    sys.exit("factory-tables: " + msg)


class Dex:
    def __init__(self, b):
        self.b = b
        self.strings, self.types, self.fields, self.methods = (self.u32(o) for o in (0x3C, 0x44, 0x54, 0x5C))
        self.nclasses, self.classes = self.u32(0x60), self.u32(0x64)

    def u16(self, o):
        return struct.unpack_from("<H", self.b, o)[0]

    def u32(self, o):
        return struct.unpack_from("<I", self.b, o)[0]

    def leb(self, o):
        r = shift = 0
        while True:
            x = self.b[o]
            o += 1
            r |= (x & 127) << shift
            shift += 7
            if x < 128:
                return r, o

    def string(self, i):
        _, o = self.leb(self.u32(self.strings + 4 * i))
        return self.b[o:self.b.index(0, o)].decode("utf-8", "replace")

    def type(self, i):
        return self.string(self.u32(self.types + 4 * i))

    def clinit(self, name):
        """The code offset of class name's static initializer, or None."""
        for c in range(self.nclasses):
            p = self.classes + 32 * c
            data = self.u32(p + 24)
            if not data or self.type(self.u32(p)) != name:
                continue
            counts, o = [], data
            for _ in range(4):
                n, o = self.leb(o)
                counts.append(n)
            for _ in range(2 * (counts[0] + counts[1])):
                _, o = self.leb(o)
            index = 0
            for _ in range(counts[2]):
                d, o = self.leb(o)
                _, o = self.leb(o)
                code, o = self.leb(o)
                index += d
                if self.string(self.u32(self.methods + 8 * index + 4)) == "<clinit>":
                    return code
        return None


def signed(v, bits):
    return v - (1 << bits) if v >> (bits - 1) else v


def tables(dex, code):
    end, at, pc, reg, found = dex.u32(code + 12), code + 16, 0, {}, {}
    while pc < end:
        a = at + 2 * pc
        w = dex.u16(a)
        op, aa, lo, hi = w & 255, w >> 8, (w >> 8) & 15, w >> 12
        if op == 0x00 and w:
            die("ran into a data block")
        if op not in WIDTH:
            die("unknown instruction 0x%02x in the initializer" % op)
        if op == 0x0E:
            break
        if op == 0x12:
            reg[lo] = signed(hi, 4)
        elif op == 0x13:
            reg[aa] = signed(dex.u16(a + 2), 16)
        elif op == 0x14:
            reg[aa] = dex.u32(a + 2)
        elif op == 0x01 or op == 0x07:
            reg[lo] = reg.get(hi)
        elif op == 0x02 or op == 0x08:
            reg[aa] = reg.get(dex.u16(a + 2))
        elif op == 0x23:
            reg[lo] = [None] * reg[hi]
        elif op == 0x26:
            p = a + 2 * signed(dex.u32(a + 2), 32)
            if dex.u16(p) != 0x300 or dex.u16(p + 2) != 2:
                die("a row is not an array of shorts")
            n = dex.u32(p + 4)
            reg[aa][:] = struct.unpack_from("<%dh" % n, dex.b, p + 8)
        elif op == 0x4D:
            x = dex.u16(a + 2)
            reg[x & 255][reg[x >> 8]] = reg[aa]
        elif op == 0x69:
            f = dex.fields + 8 * dex.u16(a + 2)
            name = dex.string(dex.u32(f + 4))
            if name in TABLES:
                found[name] = reg[aa]
                if len(found) == len(TABLES):
                    return found
        elif op in (0x1A, 0x1C, 0x22):
            reg[aa] = None
        pc += WIDTH[op]
    die("no %s in the initializer" % ", ".join(sorted(set(TABLES) - set(found))))


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    v = open(sys.argv[1], "rb").read()
    i = v.find(b"dex\n03")
    while i >= 0:
        size = struct.unpack_from("<I", v, i + 0x20)[0] if i + 0x70 <= len(v) else 0
        if 0x70 < size <= len(v) - i:
            dex = Dex(v[i:i + size])
            code = dex.clinit(CLASS)
            if code:
                found = tables(dex, code)
                for name, rows in found.items():
                    if not rows or any(not r or len(r) != 2 or not all(0 <= x < 256 for x in r) for r in rows):
                        die("a row of %s is not a register and a byte" % name)
                for name, file in TABLES.items():
                    with open(os.path.join(sys.argv[2], file), "wb") as f:
                        f.write(bytes(x for r in found[name] for x in r))
                    print("%s: %d register writes" % (file, len(found[name])))
                return
            i += size
        else:
            i += 4
        i = v.find(b"dex\n03", i)
    die("no class %s in %s" % (CLASS, sys.argv[1]))


main()
