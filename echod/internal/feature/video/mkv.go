package video

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"time"
)

// A streaming reader for the Matroska ffmpeg writes with `-c:v copy -bsf:v extract_extradata -f
// matroska pipe:3` (DemuxArgs): the video's compressed packets, with their presentation times, in
// the form the hardware decoder takes (Annex-B), and the parameter sets from the track's CodecPrivate.
//
// The pipe is not seekable, so ffmpeg writes the segment, and possibly clusters, with no size. The reader
// does not track where a master element ends: it reads every element's header in turn, steps into the
// ones that hold what it wants (Segment, Info, Tracks, TrackEntry, Cluster, BlockGroup) and skips the
// rest. That handles unknown sizes with no special case. Everything it allocates is bounded, and a
// stream that is not Matroska, or is cut or made up, ends in an error, never a panic.

// Element IDs, with their marker bits kept as the format writes them.
const (
	idEBML        = 0x1A45DFA3
	idSegment     = 0x18538067
	idInfo        = 0x1549A966
	idTimecodeSc  = 0x2AD7B1
	idTracks      = 0x1654AE6B
	idTrackEntry  = 0xAE
	idTrackNumber = 0xD7
	idTrackType   = 0x83
	idCodecID     = 0x86
	idCodecPriv   = 0x63A2
	idCluster     = 0x1F43B675
	idTimecode    = 0xE7
	idSimpleBlock = 0xA3
	idBlockGroup  = 0xA0
	idBlock       = 0xA1
)

const (
	// mkvMaxPacket bounds one packet: the decoder's input memfd (vdec.InputBytes) is 2 MiB.
	mkvMaxPacket = 2 << 20
	// mkvMaxPrivate bounds CodecPrivate: a few parameter sets.
	mkvMaxPrivate = 64 << 10
	// mkvMaxSmall bounds the numeric and string elements it reads.
	mkvMaxSmall = 64
	// mkvMaxHeader bounds the elements read before the first cluster, so a stream that never has one is
	// not read for ever.
	mkvMaxHeader = 4096
)

// Codec names of the tracks the hardware takes.
const (
	codecAVC  = "V_MPEG4/ISO/AVC"
	codecHEVC = "V_MPEGH/ISO/HEVC"
)

// MKVPacket is one video packet in decode order.
type MKVPacket struct {
	// PTS is the presentation time as the file has it (cluster time plus the block's offset, times the
	// time scale), before the player's rebasing.
	PTS time.Duration
	// Data is the access unit in Annex-B, start codes in place of length prefixes.
	Data []byte
	Key  bool
}

// MKVReader reads packets from a Matroska stream.
type MKVReader struct {
	r        *bufio.Reader
	scale    int64 // nanoseconds a tick of the time stamps
	cluster  int64 // the cluster's time, ticks
	haveTC   bool
	track    int64 // the video track's number, -1 until known
	nalLen   int   // bytes of a NAL's length prefix
	codec    string
	params   []byte // parameter sets, Annex-B
	curType  int64
	curNum   int64
	curCodec string
	inBlock  bool
	started  bool
}

// NewMKVReader reads from r.
func NewMKVReader(r io.Reader) *MKVReader {
	return &MKVReader{r: bufio.NewReaderSize(r, 256<<10), scale: 1_000_000, track: -1}
}

// Codec is the track's codec ID once Header has returned.
func (m *MKVReader) Codec() string { return m.codec }

// ParamSets is the stream's parameter sets in Annex-B, from the track's CodecPrivate.
func (m *MKVReader) ParamSets() []byte { return m.params }

// Header reads up to the first cluster, and so knows the codec and its parameter sets.
func (m *MKVReader) Header() error {
	if m.started {
		return nil
	}
	for n := 0; !m.haveTC && n < mkvMaxHeader; n++ {
		id, size, err := m.element()
		if err != nil {
			return err
		}
		if id == idSimpleBlock || id == idBlock {
			return fmtErr("matroska: a block before its cluster's time")
		}
		if err := m.handle(id, size); err != nil {
			return err
		}
	}
	if m.codec == "" || m.params == nil {
		return fmtErr("matroska: no video track with parameter sets")
	}
	m.started = true
	return nil
}

// Next is the next video packet, io.EOF after the last.
func (m *MKVReader) Next() (MKVPacket, error) {
	if !m.started {
		if err := m.Header(); err != nil {
			return MKVPacket{}, err
		}
	}
	for {
		id, size, err := m.element()
		if err != nil {
			return MKVPacket{}, err
		}
		switch id {
		case idSimpleBlock, idBlock:
			p, ok, err := m.block(size, id == idSimpleBlock)
			if err != nil {
				return MKVPacket{}, err
			}
			if ok {
				return p, nil
			}
		default:
			if err := m.handle(id, size); err != nil {
				return MKVPacket{}, err
			}
		}
	}
}

// element reads an element's ID and size. A size of -1 is unknown.
func (m *MKVReader) element() (id uint32, size int64, err error) {
	b, err := m.r.ReadByte()
	if err != nil {
		return 0, 0, err
	}
	n := 0
	for mask := byte(0x80); n < 4 && b&mask == 0; mask >>= 1 {
		n++
	}
	if n >= 4 {
		return 0, 0, fmtErr("matroska: bad element ID")
	}
	id = uint32(b)
	for i := 0; i < n; i++ {
		c, err := m.r.ReadByte()
		if err != nil {
			return 0, 0, noEOF(err)
		}
		id = id<<8 | uint32(c)
	}
	size, err = m.vint()
	return id, size, err
}

// vint reads a size: -1 for the unknown marker.
func (m *MKVReader) vint() (int64, error) {
	b, err := m.r.ReadByte()
	if err != nil {
		return 0, noEOF(err)
	}
	if b == 0 {
		return 0, fmtErr("matroska: bad size")
	}
	n := 0
	for mask := byte(0x80); b&mask == 0; mask >>= 1 {
		n++
	}
	v := uint64(b) & (0xFF >> (n + 1))
	allOnes := v == uint64(0xFF>>(n+1))
	for i := 0; i < n; i++ {
		c, err := m.r.ReadByte()
		if err != nil {
			return 0, noEOF(err)
		}
		v = v<<8 | uint64(c)
		allOnes = allOnes && c == 0xFF
	}
	if allOnes {
		return -1, nil
	}
	if v > 1<<62 {
		return 0, fmtErr("matroska: size too large")
	}
	return int64(v), nil
}

// noEOF makes a stream cut inside an element an error rather than its clean end.
func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// handle acts on an element whose header has been read: steps into the ones that hold what is wanted,
// reads the few values, skips the rest.
func (m *MKVReader) handle(id uint32, size int64) error {
	switch id {
	case idSegment, idInfo, idTracks, idBlockGroup:
		return nil // its children follow
	case idTrackEntry:
		m.curType, m.curNum, m.curCodec = 0, 0, ""
		return nil
	case idCluster:
		m.haveTC = false
		return nil
	case idTimecodeSc:
		v, err := m.uint(size)
		if err != nil {
			return err
		}
		if v < 1 || v > 1_000_000_000 {
			return fmtErr("matroska: time scale %d", v)
		}
		m.scale = int64(v)
	case idTimecode:
		v, err := m.uint(size)
		if err != nil {
			return err
		}
		if v > 1<<52 {
			return fmtErr("matroska: cluster time %d", v)
		}
		m.cluster, m.haveTC = int64(v), true
	case idTrackNumber:
		v, err := m.uint(size)
		if err != nil {
			return err
		}
		m.curNum = int64(v)
		return m.trackFields()
	case idTrackType:
		v, err := m.uint(size)
		if err != nil {
			return err
		}
		m.curType = int64(v)
		return m.trackFields()
	case idCodecID:
		b, err := m.small(size)
		if err != nil {
			return err
		}
		m.curCodec = string(bytes.TrimRight(b, "\x00"))
		return m.trackFields()
	case idCodecPriv:
		if size < 0 || size > mkvMaxPrivate {
			return fmtErr("matroska: codec private of %d bytes", size)
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(m.r, buf); err != nil {
			return noEOF(err)
		}
		return m.takePrivate(buf)
	default:
		if size < 0 {
			return fmtErr("matroska: element %#x of no size", id)
		}
		_, err := io.CopyN(io.Discard, m.r, size)
		return noEOF(err)
	}
	return nil
}

// trackFields picks the first video track the hardware takes, once its number, type and codec are
// all known (their order in the entry is the muxer's).
func (m *MKVReader) trackFields() error {
	if m.track < 0 && m.curType == 1 && m.curNum > 0 && (m.curCodec == codecAVC || m.curCodec == codecHEVC) {
		m.track, m.codec = m.curNum, m.curCodec
	}
	return nil
}

func (m *MKVReader) takePrivate(b []byte) error {
	if m.params != nil || m.curCodec != m.codec || m.codec == "" {
		return nil // not the chosen track's
	}
	var err error
	switch m.codec {
	case codecAVC:
		m.params, m.nalLen, err = avcParams(b)
	case codecHEVC:
		m.params, m.nalLen, err = hevcParams(b)
	}
	if err == nil && len(m.params) == 0 {
		err = fmtErr("matroska: no parameter sets in the codec private")
	}
	return err
}

// uint reads an unsigned integer element of size bytes.
func (m *MKVReader) uint(size int64) (uint64, error) {
	if size < 0 || size > 8 {
		return 0, fmtErr("matroska: an integer of %d bytes", size)
	}
	b, err := m.small(size)
	if err != nil {
		return 0, err
	}
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v, nil
}

func (m *MKVReader) small(size int64) ([]byte, error) {
	if size < 0 || size > mkvMaxSmall {
		return nil, fmtErr("matroska: a value of %d bytes", size)
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(m.r, b); err != nil {
		return nil, noEOF(err)
	}
	return b, nil
}

// block reads a SimpleBlock or Block of size bytes; ok is false for another track's.
func (m *MKVReader) block(size int64, simple bool) (MKVPacket, bool, error) {
	if size < 4 || size > mkvMaxPacket+16 {
		return MKVPacket{}, false, fmtErr("matroska: a block of %d bytes", size)
	}
	if !m.haveTC {
		return MKVPacket{}, false, fmtErr("matroska: a block before its cluster's time")
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(m.r, buf); err != nil {
		return MKVPacket{}, false, noEOF(err)
	}
	// Track number (a size-style vint), 16-bit signed offset, flags.
	n := 0
	for mask := byte(0x80); n < 8 && buf[0]&mask == 0; mask >>= 1 {
		n++
	}
	if n >= 4 || len(buf) < n+4 {
		return MKVPacket{}, false, fmtErr("matroska: bad block header")
	}
	num := int64(buf[0] & (0xFF >> (n + 1)))
	for i := 1; i <= n; i++ {
		num = num<<8 | int64(buf[i])
	}
	if num != m.track {
		return MKVPacket{}, false, nil
	}
	off := int64(int16(binary.BigEndian.Uint16(buf[n+1:])))
	flags := buf[n+3]
	if flags&0x06 != 0 {
		return MKVPacket{}, false, fmtErr("matroska: a laced video block")
	}
	data, err := toAnnexB(buf[n+4:], m.nalLen)
	if err != nil {
		return MKVPacket{}, false, err
	}
	ticks := m.cluster + off
	if ticks > math.MaxInt64/m.scale || ticks < math.MinInt64/m.scale {
		return MKVPacket{}, false, fmtErr("matroska: time %d out of range", ticks)
	}
	return MKVPacket{
		PTS:  time.Duration(ticks * m.scale),
		Data: data,
		Key:  simple && flags&0x80 != 0,
	}, true, nil
}

var startCode = []byte{0, 0, 0, 1}

// toAnnexB turns a length-prefixed packet (prefix of n bytes) into Annex-B.
func toAnnexB(b []byte, n int) ([]byte, error) {
	if n < 1 || n > 4 {
		return nil, fmtErr("matroska: no NAL length size")
	}
	out := make([]byte, 0, len(b)+16)
	for len(b) > 0 {
		if len(b) < n {
			return nil, fmtErr("matroska: a cut NAL length")
		}
		var l uint32
		for _, c := range b[:n] {
			l = l<<8 | uint32(c)
		}
		b = b[n:]
		if l == 0 || int64(l) > int64(len(b)) {
			return nil, fmtErr("matroska: a NAL of %d bytes in %d", l, len(b))
		}
		out = append(out, startCode...)
		out = append(out, b[:l]...)
		b = b[l:]
	}
	if len(out) == 0 {
		return nil, fmtErr("matroska: an empty packet")
	}
	return out, nil
}

// avcParams reads an avcC record: the SPS and PPS in Annex-B, and the NAL length size.
func avcParams(b []byte) ([]byte, int, error) {
	if len(b) < 7 || b[0] != 1 {
		return nil, 0, fmtErr("matroska: not an avcC record")
	}
	nalLen := int(b[4]&3) + 1
	var out []byte
	pos := 5
	for pass, count := 0, int(b[pos]&0x1F); pass < 2; pass++ {
		pos++
		for i := 0; i < count; i++ {
			if pos+2 > len(b) {
				return nil, 0, fmtErr("matroska: a cut avcC")
			}
			l := int(binary.BigEndian.Uint16(b[pos:]))
			pos += 2
			if l == 0 || pos+l > len(b) {
				return nil, 0, fmtErr("matroska: a cut avcC")
			}
			out = append(append(out, startCode...), b[pos:pos+l]...)
			pos += l
		}
		if pass == 0 {
			if pos >= len(b) {
				return nil, 0, fmtErr("matroska: an avcC with no PPS")
			}
			count = int(b[pos])
		}
	}
	return out, nalLen, nil
}

// hevcParams reads an hvcC record: the VPS, SPS and PPS in Annex-B, and the NAL length size.
func hevcParams(b []byte) ([]byte, int, error) {
	if len(b) < 23 || b[0] != 1 {
		return nil, 0, fmtErr("matroska: not an hvcC record")
	}
	nalLen := int(b[21]&3) + 1
	var out []byte
	pos := 23
	for a := 0; a < int(b[22]); a++ {
		if pos+3 > len(b) {
			return nil, 0, fmtErr("matroska: a cut hvcC")
		}
		typ := b[pos] & 0x3F
		num := int(binary.BigEndian.Uint16(b[pos+1:]))
		pos += 3
		for i := 0; i < num; i++ {
			if pos+2 > len(b) {
				return nil, 0, fmtErr("matroska: a cut hvcC")
			}
			l := int(binary.BigEndian.Uint16(b[pos:]))
			pos += 2
			if l == 0 || pos+l > len(b) {
				return nil, 0, fmtErr("matroska: a cut hvcC")
			}
			if typ >= 32 && typ <= 34 { // VPS, SPS, PPS
				out = append(append(out, startCode...), b[pos:pos+l]...)
			}
			pos += l
		}
	}
	return out, nalLen, nil
}

// formatError is a stream that is not the Matroska it should be, as against one that ended or could not
// be read.
type formatError string

func (e formatError) Error() string { return string(e) }

func fmtErr(format string, a ...any) error { return formatError(fmt.Sprintf(format, a...)) }
