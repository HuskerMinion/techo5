#!/usr/bin/env python3
"""Would the clock's stock kernel take these modules?

    check-modules.py <stock-symvers.txt> <vermagic> <module.ko>...

Each module must have the kernel's vermagic, and the kernel's version (CRC) for every symbol it imports.
A symbol the stock list does not have must come from one of the other modules given, with that module's
version of it. Exits 1 with what differs.
"""
import struct
import sys


def sections(data):
    """name -> contents of a little-endian ELF64 file's sections."""
    if data[:6] != b'\x7fELF\x02\x01':
        raise ValueError('not a 64-bit little-endian ELF file')
    off, = struct.unpack_from('<Q', data, 0x28)
    size, count, names = struct.unpack_from('<HHH', data, 0x3a)
    heads = [struct.unpack_from('<IIQQQQIIQQ', data, off + i * size) for i in range(count)]
    table = data[heads[names][4]:heads[names][4] + heads[names][5]]
    out = {}
    for h in heads:
        name = table[h[0]:table.index(b'\0', h[0])].decode()
        out[name] = (b'' if h[1] == 8 else data[h[4]:h[4] + h[5]], h)
    return out


def module(path):
    """(vermagic, {imported symbol: CRC}, {undefined symbols}, {exported symbol: CRC})."""
    with open(path, 'rb') as f:
        secs = sections(f.read())
    magic = [s[9:].decode() for s in secs['.modinfo'][0].split(b'\0') if s.startswith(b'vermagic=')]
    ver = secs['__versions'][0]
    imports = {}
    for i in range(0, len(ver), 64):
        crc, name = struct.unpack_from('<Q56s', ver, i)
        imports[name.split(b'\0')[0].decode()] = crc
    strtab = secs['.strtab'][0]
    undefined, exports = set(), {}
    symtab = secs['.symtab'][0]
    for i in range(24, len(symtab), 24):
        name, _info, _other, shndx, value, _size = struct.unpack_from('<IBBHQQ', symtab, i)
        name = strtab[name:strtab.index(b'\0', name)].decode()
        if shndx == 0 and name:
            undefined.add(name)
        elif shndx == 0xfff1 and name.startswith('__crc_'):
            exports[name[6:]] = value & 0xffffffff
    return magic[0] if magic else '', imports, undefined, exports


def check(stock, vermagic, mods):
    """What would stop the kernel from taking mods (path -> module()), as lines of text."""
    bad = []
    exports = {}
    for m in mods.values():
        exports.update(m[3])
    for path, (magic, imports, undefined, _) in sorted(mods.items()):
        if magic.strip() != vermagic:
            bad.append('%s: vermagic %r is not the stock kernel\'s' % (path, magic))
        for name in sorted(undefined - set(imports)):
            bad.append('%s: %s has no version' % (path, name))
        for name, crc in sorted(imports.items()):
            want = stock.get(name, exports.get(name))
            if want is None:
                bad.append('%s: %s is not in the stock kernel' % (path, name))
            elif want != crc:
                bad.append('%s: %s is 0x%08x, the stock kernel\'s 0x%08x' % (path, name, crc, want))
    return bad


def main(argv):
    if len(argv) < 4:
        sys.exit(__doc__)
    stock = {}
    with open(argv[1]) as f:
        for line in f:
            crc, name = line.split()
            stock[name] = int(crc, 16)
    mods = {p: module(p) for p in argv[3:]}
    bad = check(stock, argv[2], mods)
    for line in bad:
        print(line, file=sys.stderr)
    if bad:
        return 1
    print('%d modules, %d imports: all the stock kernel\'s versions' %
          (len(mods), sum(len(m[1]) for m in mods.values())))
    return 0


if __name__ == '__main__':
    sys.exit(main(sys.argv))
