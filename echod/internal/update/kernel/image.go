package kernel

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// An athena boot image is an Android boot image (header version 1) as tools/linux/athena/kernel's
// pack.py makes it: the kernel with the device tree after it, and a small ramdisk of firmware. The
// device tree holds the amp tuning slot (tools/linux/athena/kernel/dsp_slot.py). The released image
// carries the slot empty; the installer fills it with the unit's own tuning and re-signs the header.
// The code here is the installer's (tools/install-athena.py, BootImage, fill_slot, read_slot), so a
// kernel this writes is the one the installer would have.

const (
	slotSize = 8192
	slotHead = 44
	slotMax  = slotSize - slotHead
	headerID = 576 // the 32-byte id in the header: SHA-1 over the parts, zero padded
)

var slotMagic = []byte("T5DSP" + "CF1")

// knownTables are the amp tunings the installer accepts, by the sha256 of the table (install-athena.py,
// KNOWN_AMP_TABLES). A slot holding anything else is not written into a new kernel.
var knownTables = map[string]string{
	"8c14a75c68e77d071cfc512f2fbeb002351eb2f26b0ee945bd94e87b10c45c49": "Fire OS 7080, table A",
	"5f3f4ddbcb081b6ac49a361c529ef99fcb010cee0100ae37088d831601ba9248": "Fire OS 7080, table B",
}

type image struct {
	data                              []byte
	kernelSize, ramdiskSize, secondSz uint32
	page, version                     uint32
	kernelAt, ramdiskAt, secondAt     int
	dtbo, dtb                         []byte
	extent                            int // where the image ends, page aligned: the bytes LK reads
}

func pad(n, page int) int { return (n + page - 1) / page * page }

// parseImage reads an Android boot image header, version 0 to 2.
func parseImage(data []byte) (*image, error) {
	if len(data) < 1652 || !bytes.Equal(data[:8], []byte("ANDROID!")) {
		return nil, errors.New("not an Android boot image")
	}
	u := func(at int) uint32 { return binary.LittleEndian.Uint32(data[at:]) }
	im := &image{data: data, kernelSize: u(8), ramdiskSize: u(16), secondSz: u(24), page: u(36), version: u(40)}
	switch im.page {
	case 2048, 4096, 8192, 16384:
	default:
		return nil, fmt.Errorf("page size %d", im.page)
	}
	if im.version > 2 {
		return nil, fmt.Errorf("header version %d", im.version)
	}
	// Sizes and offsets are the image's word, checked against its length in 64 bits before any of
	// them is used: on the device an int is 32 bits, and a u32 near 4 GiB would turn negative.
	n := int64(len(data))
	p := int64(im.page)
	pad64 := func(v int64) int64 { return (v + p - 1) / p * p }
	kernelAt := p
	ramdiskAt := kernelAt + pad64(int64(im.kernelSize))
	secondAt := ramdiskAt + pad64(int64(im.ramdiskSize))
	end := secondAt + int64(im.secondSz)
	if end > n {
		return nil, fmt.Errorf("%d bytes, shorter than its header says (%d)", n, end)
	}
	extent := secondAt + pad64(int64(im.secondSz))
	var dtbo, dtb []byte
	if im.version >= 1 {
		size := int64(u(1632))
		off := binary.LittleEndian.Uint64(data[1636:])
		if size > 0 {
			if off > uint64(n) || size > n-int64(off) {
				return nil, errors.New("ends inside its recovery dtbo")
			}
			dtbo = data[int64(off) : int64(off)+size]
			extent = max(extent, pad64(int64(off)+size))
		}
	}
	if im.version >= 2 {
		size := int64(u(1648))
		at := secondAt + pad64(int64(im.secondSz)) + pad64(int64(len(dtbo)))
		if at > n || size > n-at {
			return nil, errors.New("ends inside its dtb")
		}
		dtb = data[at : at+size]
		extent = max(extent, pad64(at+size))
	}
	im.kernelAt, im.ramdiskAt, im.secondAt = int(kernelAt), int(ramdiskAt), int(secondAt)
	im.dtbo, im.dtb = dtbo, dtb
	im.extent = int(min(extent, n))
	return im, nil
}

func (im *image) part(at int, size uint32) []byte { return im.data[at : at+int(size)] }

// computedID is the header's id as mkbootimg (and pack.py) make it.
func (im *image) computedID() []byte {
	h := sha1.New()
	parts := [][]byte{im.part(im.kernelAt, im.kernelSize), im.part(im.ramdiskAt, im.ramdiskSize), im.part(im.secondAt, im.secondSz)}
	if im.version >= 1 {
		parts = append(parts, im.dtbo)
	}
	if im.version >= 2 {
		parts = append(parts, im.dtb)
	}
	var n [4]byte
	for _, b := range parts {
		h.Write(b)
		binary.LittleEndian.PutUint32(n[:], uint32(len(b)))
		h.Write(n[:])
	}
	id := make([]byte, 32)
	copy(id, h.Sum(nil))
	return id
}

func (im *image) idOK() bool { return bytes.Equal(im.data[headerID:headerID+32], im.computedID()) }

// slotAt is where the tuning slot is: the magic exactly once, the whole slot inside the parts LK loads.
func (im *image) slotAt() (int, error) {
	if n := bytes.Count(im.data[:im.extent], slotMagic); n != 1 {
		return 0, fmt.Errorf("%d amp tuning slots, not one", n)
	}
	at := bytes.Index(im.data, slotMagic)
	if at < im.kernelAt || at+slotSize > im.secondAt+int(im.secondSz) {
		return 0, errors.New("the amp tuning slot is not inside the kernel, ramdisk or second stage")
	}
	return at, nil
}

// table is the tuning in the slot, checked against the slot's own sha256; nil when the slot is empty.
func (im *image) table() ([]byte, error) {
	at, err := im.slotAt()
	if err != nil {
		return nil, err
	}
	n := int(binary.LittleEndian.Uint32(im.data[at+8:]))
	if n == 0 {
		return nil, nil
	}
	if n > slotMax || n%2 != 0 {
		return nil, fmt.Errorf("amp tuning slot length %d", n)
	}
	t := im.data[at+slotHead : at+slotHead+n]
	if sum := sha256.Sum256(t); !bytes.Equal(sum[:], im.data[at+12:at+slotHead]) {
		return nil, errors.New("the amp tuning in the slot does not match its own SHA-256")
	}
	return t, nil
}

// withTable is a copy of the image's first extent bytes with table in its slot (nil: emptied) and the
// header id recomputed; the same size.
func (im *image) withTable(table []byte) ([]byte, error) {
	if len(table) > slotMax || len(table)%2 != 0 {
		return nil, fmt.Errorf("amp tuning of %d bytes", len(table))
	}
	at, err := im.slotAt()
	if err != nil {
		return nil, err
	}
	out := bytes.Clone(im.data[:im.extent])
	clear(out[at+8 : at+slotSize])
	if len(table) > 0 {
		binary.LittleEndian.PutUint32(out[at+8:], uint32(len(table)))
		sum := sha256.Sum256(table)
		copy(out[at+12:], sum[:])
		copy(out[at+slotHead:], table)
	}
	o, err := parseImage(out)
	if err != nil {
		return nil, err
	}
	copy(out[headerID:], o.computedID())
	return out, nil
}

// checkShipped: the athena kernel a slot carries, as released: a valid image, its id right, its slot
// empty.
func checkShipped(data []byte) (*image, error) {
	im, err := parseImage(data)
	if err != nil {
		return nil, err
	}
	if !im.idOK() {
		return nil, errors.New("its header id does not match its contents")
	}
	at, err := im.slotAt()
	if err != nil {
		return nil, err
	}
	// Empty as the installer means it (check_techo5_boot): nothing after the magic, not even a length
	// of zero with something left behind it, which would never compare equal to a filled slot emptied
	// and so be written again after every boot.
	for _, b := range im.data[at+len(slotMagic) : at+slotSize] {
		if b != 0 {
			return nil, errors.New("its amp tuning slot is not empty")
		}
	}
	if im.extent != len(data) {
		return nil, fmt.Errorf("%d bytes after the image's end", len(data)-im.extent)
	}
	return im, nil
}

// A Skylight boot image is header version 2 as tools/linux/skylight/kernel's pack-sky.py makes it:
// the kernel, an empty ramdisk, a Rockchip resource image and the device tree, nothing of the unit's
// own. Its command line tells TECHO5's kernel (the store as the root) from the installer image, which
// boots the same kernel for one install (rdinit=/init techo5.installer=1).

// cmdline is the header's command line.
func (im *image) cmdline() []string {
	c := im.data[64 : 64+512]
	if i := bytes.IndexByte(c, 0); i >= 0 {
		c = c[:i]
	}
	return strings.Fields(string(c))
}

// skylightBoot is whether im is TECHO5's Skylight kernel: header version 2 with a device tree, and
// the command line build.sh gives the boot image, not the installer's.
func skylightBoot(im *image) bool {
	if im.version != 2 || len(im.dtb) == 0 {
		return false
	}
	root := false
	for _, w := range im.cmdline() {
		switch {
		case w == "root=PARTLABEL=techo5-store":
			root = true
		case strings.HasPrefix(w, "rdinit=") || strings.HasPrefix(w, "techo5.installer"):
			return false
		}
	}
	return root
}

// checkShipped is checkShipped for the board: athena's (the function), or the Skylight's: a valid
// image, its id right, TECHO5's Skylight kernel, and nothing after its end.
func (b Board) checkShipped(data []byte) (*image, error) {
	if b.pair618() {
		return checkShipped618(b, data)
	}
	if b != Skylight {
		return checkShipped(data)
	}
	im, err := parseImage(data)
	if err != nil {
		return nil, err
	}
	if !im.idOK() {
		return nil, errors.New("its header id does not match its contents")
	}
	if !skylightBoot(im) {
		return nil, errors.New("it is not TECHO5's Skylight kernel (pack-sky.py, root=PARTLABEL=techo5-store)")
	}
	if im.extent != len(data) {
		return nil, fmt.Errorf("%d bytes after the image's end", len(data)-im.extent)
	}
	return im, nil
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// A cronos boot image is header version 0 (page 2048) with the kernel, device tree and ramdisk as the
// mt8163 build (tools/linux/mt8163/kernel) packs them. TECHO5's 6.18 one is told by its command line:
// the MediaTek bootopt of the unit and clk_ignore_unused, with none of Amazon's androidboot.* words
// that the 4.9 image carries.
func cronosBoot(im *image) bool {
	if im.version != 0 || im.page != 2048 {
		return false
	}
	var opt, clk bool
	for _, w := range im.cmdline() {
		switch {
		case w == "bootopt=64S3,32N2,64N2":
			opt = true
		case w == "clk_ignore_unused":
			clk = true
		case strings.HasPrefix(w, "androidboot."), w == "techo5=linux":
			return false
		}
	}
	return opt && clk
}

// pinnedCronos49 are the 4.9 TECHO5 cronos boot images the kernel package may put back and write
// over, by the sha256 of the image at its own length (the header-declared extent), not of the whole
// 16 MiB partition. Their mkbootimg id does not verify, so the id check cannot vouch for them.
// One line per unit's image: add a unit's here with where it was read.
var pinnedCronos49 = map[string]string{
	// The desk unit's boot partition on 4.9 (the TECHO5 4.9 boot image on the cronos units), 13,576,192
	// bytes of the 16 MiB partition whose own sha256 is 730937455bba....
	"795b56326fe11a266b0dc0cc888063f7c8af43dbb4aa5fbdaef3d792a545c531": "cronos 4.9 boot image (desk unit)",
	// The other two 4.9 boot images every release that shipped one published as techo5-boot-<tag>.img
	// (each hashed at its own extent from the release assets, 2026-12-20; the same ramdisk in all three):
	// a cronos installed from one of those releases holds one of them. 795b5632 above is v1.6.66 to
	// v1.6.84's. A release with another 4.9 boot image adds it here (release.ps1 refuses one that is not).
	"7e9ce93a54fc613cbfab5d15929aa06bfd6f63c2c432d6f8261b3599fc3cd791": "cronos 4.9 boot image (releases v1.6.1 to v1.6.59)",
	"3af79f059e23ca89a0529b158c009752babd9b3ef0f761ed1f0846016c93aff1": "cronos 4.9 boot image (releases v1.6.60 to v1.6.65)",
}

// pinnedRook49 are the 4.9 boot images of Echo Spots the kernel package may put back and write over,
// by the sha256 of the image at its own length, as pinnedCronos49 is. The Spot's 4.9 image is built
// per unit (install-spot.py builds it from the unit's own LineageOS boot image, its header and kernel,
// with the release's rescue initramfs), so a pin covers one unit only: any other Spot's image
// is known by the sum its 6.18 installer recorded on it (unit49File).
var pinnedRook49 = map[string]string{
	// The desk Spot's boot partition on 4.9, 13,015,040 bytes (header extent: kernel 7,014,198 and
	// ramdisk 5,997,696 at 2048-byte pages) of the 16 MiB partition whose own sha256 is cbc5b2467dcf....
	"129c8991d0d1084f7dd11360953f6e255f8b26c04f398c421066596218ec676c": "Spot 4.9 boot image (desk unit only)",
}

// pinnedCheckers49 are 4.9 boot images of 1st gen Show 5s pinned for every unit: none. Each unit's
// own is known by the sum its 6.18 installer recorded (unit49File).
var pinnedCheckers49 = map[string]string{}

// pinnedCrown49 are the same of 1st gen Show 8s: none, for the same reason.
var pinnedCrown49 = map[string]string{}

// cronosMayOverwrite says whether a cronos boot partition holds something a kernel may be written
// over (Paths.mayOverwrite for Cronos).
func cronosMayOverwrite(part []byte) error { return Paths{Board: Cronos}.mayOverwrite(part) }

// mayOverwrite says whether the board's boot partition holds something a kernel may be written over:
// TECHO5's 6.18 image for the board (id right), or a 4.9 image pinned for the board at its own length.
func (p Paths) mayOverwrite(part []byte) error {
	im, err := parseImage(part)
	if err != nil {
		return err
	}
	if p.valid49(part[:im.extent]) {
		return nil
	}
	if p.Board.is618(im) && im.idOK() {
		return nil
	}
	return errors.New("it holds neither TECHO5's 6.18 kernel nor a pinned 4.9 boot image")
}

// valid49 is whether img is a 4.9 boot image pinned for the board, or this unit's own recorded one (unit49File), at exactly its own length: what
// RestoreTo49 writes back, and what Prepare trusts as way-back-4.9.img.
func (p Paths) valid49(img []byte) bool {
	im, err := parseImage(img)
	if err != nil || len(img) != im.extent {
		return false
	}
	sum := sha(img)
	return p.Board.pinned49(sum) != "" || (sum == p.unit49() && techo549(im))
}

// unit49File holds the sha256 of this unit's own 4.9 boot image, at its own length, on a board whose
// 4.9 image is its own (the Echo Spot, the 1st gen Show 5). The 6.18 installer writes it, once it has read the image
// from the boot partition and checked it against the copy it keeps on the computer; nothing here writes
// it. It keeps a damaged or foreign image from being written back, as a pin does; it is no defense
// against root on the unit, who can write the boot partition anyway.
const unit49File = "unit-4.9.sha256"

// unit49 is the sum in unit49File, or "" when the board has none or the file is not exactly one sum.
func (p Paths) unit49() string {
	if !p.Board.spec().unit49 || p.Dir == "" {
		return ""
	}
	b, err := os.ReadFile(p.file(unit49File))
	if s := strings.TrimSuffix(string(b), "\n"); err == nil && isSum(s) {
		return s
	}
	return ""
}

// techo549 is whether im is shaped as TECHO5's own 4.9 image (install-spot.py's, the Show installer's): header version 0, 2048-byte
// pages, and TECHO5's own word on the command line, which no 6.18 image and no LineageOS image carries.
func techo549(im *image) bool {
	return im.version == 0 && im.page == 2048 && slices.Contains(im.cmdline(), "techo5=linux")
}

// knownPrev is whether a kept previous image (prev.img, at its own length) is one the board's way back
// can tell: a 4.9 image pinned for the board, or TECHO5's 6.18 image for it with its id right.
func (p Paths) knownPrev(img []byte) bool {
	im, err := parseImage(img)
	if err != nil || len(img) != im.extent {
		return false
	}
	return p.valid49(img) || (p.Board.is618(im) && im.idOK())
}

// checkShippedCronos is checkShipped618 for Cronos.
func checkShippedCronos(data []byte) (*image, error) { return checkShipped618(Cronos, data) }

// checkShipped618: the 6.18 kernel a slot of the board's 6.18 pair carries: a valid image, its id
// right, TECHO5's 6.18 image for the board, nothing after its end.
func checkShipped618(b Board, data []byte) (*image, error) {
	im, err := parseImage(data)
	if err != nil {
		return nil, err
	}
	if !im.idOK() {
		return nil, errors.New("its header id does not match its contents")
	}
	if !b.is618(im) {
		return nil, fmt.Errorf("it is not TECHO5's 6.18 kernel for %s", b.spec().what)
	}
	if im.extent != len(data) {
		return nil, fmt.Errorf("%d bytes after the image's end", len(data)-im.extent)
	}
	return im, nil
}

// The 6.18 images of the MT8163 boards (tools/linux/mt8163/kernel pack.py packs them all) have one
// shape and one command line, so those do not tell the boards apart. What does is the device tree
// appended to Image.gz in the kernel part: each board's has its own name in its root compatible
// (check-boot.py checks the same).

// boardNames are those names.
var boardNames = []string{"amazon,cronos", "amazon,checkers", "amazon,crown", "amazon,rook"}

// onlyNames is whether the device trees appended to im's kernel name the board own and no other: at
// least one has own in its root compatible, and none has another of boardNames.
func onlyNames(im *image, own string) bool {
	found := false
	for _, dt := range appendedDTBs(im.part(im.kernelAt, im.kernelSize)) {
		for _, c := range rootCompatible(dt) {
			switch {
			case c == own:
				found = true
			case slices.Contains(boardNames, c):
				return false
			}
		}
	}
	return found
}

// cronos618Boot, rookBoot, checkers618Boot and crown618Boot are whether im is TECHO5's 6.18 kernel for
// the 2nd gen Show 5, the Echo Spot, the 1st gen Show 5 and the 1st gen Show 8: cronosBoot's header and command line, and appended
// device trees naming that board and no other.
func cronos618Boot(im *image) bool   { return cronosBoot(im) && onlyNames(im, "amazon,cronos") }
func rookBoot(im *image) bool        { return cronosBoot(im) && onlyNames(im, "amazon,rook") }
func checkers618Boot(im *image) bool { return cronosBoot(im) && onlyNames(im, "amazon,checkers") }
func crown618Boot(im *image) bool    { return cronosBoot(im) && onlyNames(im, "amazon,crown") }

const fdtMagic = 0xd00dfeed

// appendedDTBs are the flattened device trees appended to the kernel part, one after another up to its
// very end: the earliest FDT header from which whole trees chain to the end. None when there is no
// such chain (a kernel part with no appended tree, or bytes after the last one).
func appendedDTBs(k []byte) [][]byte {
	magic := []byte{0xd0, 0x0d, 0xfe, 0xed}
	for at := 0; ; {
		i := bytes.Index(k[at:], magic)
		if i < 0 {
			return nil
		}
		at += i
		var dts [][]byte
		for pos := at; ; {
			if pos == len(k) {
				return dts
			}
			if len(k)-pos < 40 || binary.BigEndian.Uint32(k[pos:]) != fdtMagic {
				break
			}
			size := int64(binary.BigEndian.Uint32(k[pos+4:]))
			if size < 40 || size > int64(len(k)-pos) {
				break
			}
			dts = append(dts, k[pos:pos+int(size)])
			pos += int(size)
		}
		at++
	}
}

// rootCompatible is the root node's compatible strings in the flattened device tree dt; nil when it
// has none or dt does not parse.
func rootCompatible(dt []byte) []string {
	const (
		beginNode = 1
		endNode   = 2
		prop      = 3
		nop       = 4
	)
	if len(dt) < 40 {
		return nil
	}
	be := binary.BigEndian
	n := uint32(len(dt))
	offStruct, offStrings := be.Uint32(dt[8:]), be.Uint32(dt[12:])
	sizeStrings, sizeStruct := be.Uint32(dt[32:]), be.Uint32(dt[36:])
	if offStruct > n || sizeStruct > n-offStruct || offStrings > n || sizeStrings > n-offStrings {
		return nil
	}
	st := dt[offStruct : offStruct+sizeStruct]
	strs := dt[offStrings : offStrings+sizeStrings]
	pos := 0
	word := func() (uint32, bool) {
		if pos+4 > len(st) {
			return 0, false
		}
		v := be.Uint32(st[pos:])
		pos += 4
		return v, true
	}
	// The root node: the first BEGIN_NODE, its name empty.
	for {
		t, ok := word()
		if !ok {
			return nil
		}
		if t == nop {
			continue
		}
		if t != beginNode {
			return nil
		}
		end := bytes.IndexByte(st[pos:], 0)
		if end != 0 {
			return nil
		}
		pos += 4 // the empty name, padded
		break
	}
	// Its properties come before its first child.
	for {
		t, ok := word()
		if !ok || t == beginNode || t == endNode {
			return nil
		}
		if t == nop {
			continue
		}
		if t != prop {
			return nil
		}
		length, ok1 := word()
		nameOff, ok2 := word()
		if !ok1 || !ok2 || int64(length) > int64(len(st)-pos) || nameOff >= uint32(len(strs)) {
			return nil
		}
		val := st[pos : pos+int(length)]
		pos += (int(length) + 3) &^ 3
		name := strs[nameOff:]
		if i := bytes.IndexByte(name, 0); i >= 0 {
			name = name[:i]
		}
		if string(name) != "compatible" {
			continue
		}
		var out []string
		for _, c := range bytes.Split(val, []byte{0}) {
			if len(c) > 0 {
				out = append(out, string(c))
			}
		}
		return out
	}
}
