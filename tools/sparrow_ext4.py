"""Read one file out of an ext2/3/4 image, with the standard library only: what tools/install-sparrow.py
needs to take the Lenovo Smart Clock's Wi-Fi driver out of stock system_a and the OEM app out of oem_a,
on Windows and macOS too, where there is no debugfs.

    data = Ext4(open('system_a.bin', 'rb')).read('/lib/modules/.../wlan_drv_gen4_mt7668.ko')

Read-only, and only what Android 8.1's images use: extent trees and the older block maps, linear and
hashed directories (a hashed directory's blocks are read as linear ones, as ext4 allows), 32 and 64 bit
group descriptors. Anything else (inline data, encryption, a broken pointer) raises Ext4Error.
"""
import struct


class Ext4Error(Exception):
    pass


S_IFMT, S_IFDIR, S_IFREG, S_IFLNK = 0o170000, 0o040000, 0o100000, 0o120000
EXTENTS_FL, INLINE_DATA_FL, ENCRYPT_FL = 0x80000, 0x10000000, 0x800
INCOMPAT_64BIT = 0x80


class Ext4:
    def __init__(self, f, offset=0):
        self.f, self.offset = f, offset
        sb = self._raw(1024, 1024)
        if struct.unpack_from('<H', sb, 0x38)[0] != 0xEF53:
            raise Ext4Error('no ext2/3/4 superblock')
        self.block = 1024 << struct.unpack_from('<I', sb, 0x18)[0]
        self.inodes_per_group = struct.unpack_from('<I', sb, 0x28)[0]
        self.first_data_block = struct.unpack_from('<I', sb, 0x14)[0]
        rev = struct.unpack_from('<I', sb, 0x4C)[0]
        self.inode_size = struct.unpack_from('<H', sb, 0x58)[0] if rev else 128
        incompat = struct.unpack_from('<I', sb, 0x60)[0]
        self.desc_size = 32
        if incompat & INCOMPAT_64BIT:
            self.desc_size = struct.unpack_from('<H', sb, 0xFE)[0] or 64
        self.is64 = bool(incompat & INCOMPAT_64BIT)

    def _raw(self, pos, n):
        self.f.seek(self.offset + pos)
        b = self.f.read(n)
        if len(b) != n:
            raise Ext4Error('the image ends before byte %d' % (pos + n))
        return b

    def _blk(self, n, count=1):
        return self._raw(n * self.block, count * self.block)

    def inode(self, ino):
        if ino < 1:
            raise Ext4Error('inode %d' % ino)
        g, i = divmod(ino - 1, self.inodes_per_group)
        desc_block = self.first_data_block + 1
        d = self._raw(desc_block * self.block + g * self.desc_size, self.desc_size)
        table = struct.unpack_from('<I', d, 8)[0]
        if self.is64 and self.desc_size >= 64:
            table |= struct.unpack_from('<I', d, 0x28)[0] << 32
        return self._raw(table * self.block + i * self.inode_size, min(self.inode_size, 256))

    def _size(self, ino):
        return struct.unpack_from('<I', ino, 4)[0] | struct.unpack_from('<I', ino, 0x6C)[0] << 32

    def _blocks(self, ino):
        """The file's blocks in order, as (logical, physical, count); holes are left out."""
        flags = struct.unpack_from('<I', ino, 0x20)[0]
        if flags & (INLINE_DATA_FL | ENCRYPT_FL):
            raise Ext4Error('inline or encrypted data')
        root = ino[0x28:0x28 + 60]
        if flags & EXTENTS_FL:
            out = []
            self._extents(root, out, 0)
            return sorted(out)
        return self._blockmap(root)

    def _extents(self, node, out, depth):
        magic, entries, _max, level = struct.unpack_from('<HHHH', node, 0)
        if magic != 0xF30A or depth > 5:
            raise Ext4Error('broken extent tree')
        for k in range(entries):
            e = node[12 + 12 * k:24 + 12 * k]
            if level == 0:
                lblk, ln, hi, lo = struct.unpack('<IHHI', e)
                if ln > 32768:  # an unwritten extent reads as zeros
                    continue
                out.append((lblk, hi << 32 | lo, ln))
            else:
                _lblk, lo, hi = struct.unpack_from('<IIH', e)
                self._extents(self._blk(hi << 32 | lo), out, depth + 1)

    def _blockmap(self, root):
        ptrs = struct.unpack('<15I', root)
        per = self.block // 4
        out = []
        lblk = 0

        def walk(b, level):
            nonlocal lblk
            if level == 0:
                if b:
                    out.append((lblk, b, 1))
                lblk += 1
                return
            if not b:
                lblk += per ** level
                return
            for p in struct.unpack('<%dI' % per, self._blk(b)):
                walk(p, level - 1)

        for p in ptrs[:12]:
            walk(p, 0)
        for level, p in ((1, ptrs[12]), (2, ptrs[13]), (3, ptrs[14])):
            walk(p, level)
        return out

    def _data(self, ino):
        size = self._size(ino)
        buf = bytearray(size)
        for lblk, pblk, n in self._blocks(ino):
            start = lblk * self.block
            if start >= size:
                continue
            chunk = self._blk(pblk, n)[:size - start]
            buf[start:start + len(chunk)] = chunk
        return bytes(buf)

    def _lookup(self, dir_ino, name):
        data = self._data(self.inode(dir_ino))
        want = name.encode()
        pos = 0
        while pos + 8 <= len(data):
            ino, rec_len, name_len = struct.unpack_from('<IHB', data, pos)
            if rec_len < 8:
                raise Ext4Error('broken directory entry')
            if ino and data[pos + 8:pos + 8 + name_len] == want:
                return ino
            pos += rec_len
        return None

    def read(self, path):
        ino = 2
        for part in [p for p in path.split('/') if p]:
            node = self.inode(ino)
            if struct.unpack_from('<H', node, 0)[0] & S_IFMT != S_IFDIR:
                raise Ext4Error('%s: not a directory on the way' % path)
            ino = self._lookup(ino, part)
            if ino is None:
                raise Ext4Error('%s: not found' % path)
        node = self.inode(ino)
        if struct.unpack_from('<H', node, 0)[0] & S_IFMT != S_IFREG:
            raise Ext4Error('%s: not a regular file' % path)
        return self._data(node)
