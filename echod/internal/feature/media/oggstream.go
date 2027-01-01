package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"

	"github.com/jfreymuth/oggvorbis"
	"github.com/pion/opus"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Ogg Vorbis and Ogg Opus streams, as Icecast radio stations and fetched clips serve them (#928).
//
// Icecast serves Ogg radio as a chained physical bitstream: each song is its own logical bitstream
// with a fresh beginning-of-stream (BOS) header, comment tags and serial number, ending in an
// end-of-stream (EOS) page before the next song's BOS page starts immediately on the same HTTP
// response. Neither github.com/jfreymuth/oggvorbis nor github.com/pion/opus/pkg/oggreader crosses
// chained boundaries on its own, and both expect a single codec.
//
// So this file reads the Ogg page layer itself (RFC 3533), checking each page's CRC-32 and
// resyncing past damaged stretches on live radio, then hands each logical bitstream to the decoder
// its BOS identification packet names:
//   - "OpusHead": Ogg Opus (RFC 7845), decoded at 48 kHz stereo by github.com/pion/opus (already in
//     go.mod for Sendspin), honoring pre-skip, Q7.8 output gain and EOS granule trimming.
//   - "\x01vorbis": Ogg Vorbis (Vorbis I), decoded by github.com/jfreymuth/oggvorbis through a
//     page-bounded reader that stops cleanly at the logical bitstream's end so the next chained song
//     is left untouched for the next decoder.

// oggTypes are the MIME types Icecast and other servers use for Ogg, Ogg Vorbis and Ogg Opus (#928).
var oggTypes = []string{"audio/ogg", "application/ogg", "audio/opus", "audio/vorbis"}

// oggCapture is the 4-byte capture pattern that opens every Ogg page (RFC 3533).
var oggCapture = []byte("OggS")

const (
	// Ogg page header type flags (RFC 3533 §6).
	oggFlagContinued = 0x01
	oggFlagBOS       = 0x02
	oggFlagEOS       = 0x04

	// oggNoGranule is the RFC 3533 sentinel (-1 in two's complement) meaning no packet finishes on
	// this page.
	oggNoGranule = ^uint64(0)

	// oggSyncMost is how far into a stream a valid Ogg page is looked for before giving up, matching
	// syncMost for MP3 so garbage labeled audio/ogg does not scan forever.
	oggSyncMost = 256 << 10

	// oggResyncCRCMost bounds the total bytes hashed by failed CRC-32 checks since the last valid
	// Ogg page, so a crafted stream packed with overlapping "OggS" headers claiming ~65 KB pages
	// cannot amplify CPU work by ~10,000x.
	oggResyncCRCMost = 4 << 20

	// oggMaxHeaderBytes bounds an OpusTags or Vorbis header packet, so a lying stream of unbroken
	// 255-byte lacing segments cannot keep the reader spinning or allocating forever.
	oggMaxHeaderBytes = 8 << 20

	// oggMaxAudioPacket bounds one reassembled Opus audio packet. RFC 6716 caps a 120 ms packet well
	// under 64 KB; 128 KB leaves headroom while refusing unbounded malformed lacing.
	oggMaxAudioPacket = 128 << 10

	// oggMaxVorbisAudioPacket bounds one Vorbis audio packet fed to oggvorbis. Real Vorbis audio
	// packets are a few KB even at high multichannel bitrates; 1 MiB leaves generous headroom while
	// stopping an unbounded continuing packet.
	oggMaxVorbisAudioPacket = 1 << 20

	// mostOggChannels and the rate bounds keep a Vorbis stream claiming something absurd from being
	// taken on, matching FLAC's bounds (flacstream.go).
	mostOggChannels = 8
	leastOggRate    = 8000
	mostOggRate     = 192000

	// mostOggErrors is how many bad Opus audio packets in a row are skipped before giving up,
	// matching mostResyncs for MP3.
	mostOggErrors = 20

	// opusMaxFrameSamples is the longest Opus packet RFC 6716 allows at 48 kHz: 120 ms per channel.
	opusMaxFrameSamples = 5760
)

// errUnsupportedOggCodec marks an Ogg logical bitstream whose codec or channel mapping this device
// does not decode (for example Ogg Speex, Ogg Theora, or multichannel Opus), so pcmSource turns it
// into unplayable and hands it on to the music library when one is set up (#928).
var errUnsupportedOggCodec = errors.New("unsupported ogg codec")

// streamIsOgg is whether a stream starts with the Ogg capture pattern or its server names an Ogg
// content type (#928).
func streamIsOgg(head []byte, contentType string) bool {
	if len(head) >= 4 && string(head[:4]) == "OggS" {
		return true
	}
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	return slices.Contains(oggTypes, ct)
}

// oggCRCTable is the lookup table for Ogg's direct (unreflected) CRC-32 with generator 0x04c11db7,
// initial value 0 and no final XOR (RFC 3533 §6).
var oggCRCTable = func() [256]uint32 {
	var t [256]uint32
	const poly = 0x04c11db7
	for i := range uint32(256) {
		r := i << 24
		for range 8 {
			if r&0x80000000 != 0 {
				r = (r << 1) ^ poly
			} else {
				r <<= 1
			}
		}
		t[i] = r
	}
	return t
}()

// oggCRC is the RFC 3533 checksum of an Ogg page, with the 4-byte checksum field at offset 22..25
// treated as zero.
func oggCRC(page []byte) uint32 {
	var crc uint32
	for i, b := range page {
		if i >= 22 && i < 26 {
			b = 0
		}
		crc = (crc << 8) ^ oggCRCTable[byte(crc>>24)^b]
	}
	return crc
}

// oggPage is one validated Ogg page: its complete raw bytes (for passing straight to oggvorbis) and
// its parsed header fields and slices.
type oggPage struct {
	raw        []byte
	headerType byte
	granule    uint64
	serial     uint32
	seq        uint32
	lacing     []byte
	body       []byte
}

func (p *oggPage) isBOS() bool { return p.headerType&oggFlagBOS != 0 }
func (p *oggPage) isEOS() bool { return p.headerType&oggFlagEOS != 0 }

// firstPacket is the first complete packet carried on pg, or false if the page has no complete
// packet. RFC 3533 requires every BOS identification header to fit on its BOS page.
func firstPacket(pg *oggPage) ([]byte, bool) {
	off := 0
	for _, l := range pg.lacing {
		off += int(l)
		if l < 255 {
			return pg.body[:off], true
		}
	}
	return nil, false
}

// oggPageReader reads validated Ogg pages from an underlying stream, resyncing on "OggS" and CRC-32
// across damaged bytes and holding a one-page pushback slot so a chained stream that begins without
// an EOS page on the previous one is never lost.
type oggPageReader struct {
	r         io.Reader
	buf       []byte
	pos       int
	eof       bool
	seenAny   bool
	scanned   int
	resyncCRC int
	pending   *oggPage
}

func (p *oggPageReader) avail() int { return len(p.buf) - p.pos }

func (p *oggPageReader) pushBack(pg *oggPage) { p.pending = pg }

func (p *oggPageReader) discard(n int) {
	p.pos += n
	if p.pos >= len(p.buf) {
		p.buf = p.buf[:0]
		p.pos = 0
	} else if p.pos >= 16384 && p.pos*2 >= len(p.buf) {
		kept := copy(p.buf, p.buf[p.pos:])
		p.buf = p.buf[:kept]
		p.pos = 0
	}
}

// fill ensures at least want unread bytes sit in p.buf, or returns io.EOF (or a read error).
func (p *oggPageReader) fill(want int) error {
	for p.avail() < want {
		if p.eof {
			return io.EOF
		}
		if p.pos > 0 && p.avail() == 0 {
			p.buf = p.buf[:0]
			p.pos = 0
		} else if p.pos > 0 && cap(p.buf)-len(p.buf) < want-p.avail() {
			kept := copy(p.buf, p.buf[p.pos:])
			p.buf = p.buf[:kept]
			p.pos = 0
		}
		if cap(p.buf)-len(p.buf) < want-p.avail() {
			size := max(want, 4096)
			if dbl := cap(p.buf) * 2; dbl > size {
				size = dbl
			}
			grown := make([]byte, p.avail(), size)
			copy(grown, p.buf[p.pos:])
			p.buf = grown
			p.pos = 0
		}
		end := len(p.buf)
		n, err := p.r.Read(p.buf[end:cap(p.buf)])
		p.buf = p.buf[:end+n]
		if err != nil {
			if errors.Is(err, io.EOF) {
				p.eof = true
				if p.avail() >= want {
					return nil
				}
				return io.EOF
			}
			return err
		}
	}
	return nil
}

// nextPage returns the next CRC-validated Ogg page, scanning past garbage up to oggSyncMost bytes.
func (p *oggPageReader) nextPage() (*oggPage, error) {
	if p.pending != nil {
		pg := p.pending
		p.pending = nil
		return pg, nil
	}
	for {
		if p.scanned >= oggSyncMost {
			return nil, errors.New("ogg: no valid Ogg page found in the stream")
		}
		if err := p.fill(4); err != nil {
			if errors.Is(err, io.EOF) {
				if !p.seenAny && p.avail() > 0 {
					return nil, errors.New("ogg: no valid Ogg page found in the stream")
				}
				return nil, io.EOF
			}
			return nil, err
		}
		b := p.buf[p.pos:]
		idx := bytes.Index(b, oggCapture)
		if idx < 0 {
			// Keep the last 3 bytes in case "OggS" straddles the end of the buffer.
			drop := len(b) - 3
			if p.eof {
				drop = len(b)
			}
			if drop > 0 {
				p.discard(drop)
				p.scanned += drop
			}
			if p.eof {
				if !p.seenAny {
					return nil, errors.New("ogg: no valid Ogg page found in the stream")
				}
				return nil, io.EOF
			}
			if err := p.fill(p.avail() + 1); err != nil {
				if errors.Is(err, io.EOF) {
					continue
				}
				return nil, err
			}
			continue
		}
		if idx > 0 {
			p.discard(idx)
			p.scanned += idx
			continue
		}
		if err := p.fill(27); err != nil {
			if errors.Is(err, io.EOF) {
				p.discard(1)
				p.scanned++
				continue
			}
			return nil, err
		}
		hdr := p.buf[p.pos:]
		if hdr[4] != 0 { // RFC 3533 defines only stream structure version 0
			p.discard(1)
			p.scanned++
			continue
		}
		nseg := int(hdr[26])
		if err := p.fill(27 + nseg); err != nil {
			if errors.Is(err, io.EOF) {
				p.discard(1)
				p.scanned++
				continue
			}
			return nil, err
		}
		hdr = p.buf[p.pos:]
		bodyLen := 0
		for _, l := range hdr[27 : 27+nseg] {
			bodyLen += int(l)
		}
		pageLen := 27 + nseg + bodyLen
		if err := p.fill(pageLen); err != nil {
			if errors.Is(err, io.EOF) {
				p.discard(1)
				p.scanned++
				continue
			}
			return nil, err
		}
		raw := p.buf[p.pos : p.pos+pageLen]
		if oggCRC(raw) != binary.LittleEndian.Uint32(raw[22:26]) {
			p.resyncCRC += pageLen
			if p.resyncCRC >= oggResyncCRCMost {
				return nil, errors.New("ogg: too many invalid Ogg pages while resyncing")
			}
			p.discard(1)
			p.scanned++
			continue
		}
		cp := make([]byte, pageLen)
		copy(cp, raw)
		p.discard(pageLen)
		p.scanned = 0
		p.resyncCRC = 0
		p.seenAny = true
		return &oggPage{
			raw:        cp,
			headerType: cp[5],
			granule:    binary.LittleEndian.Uint64(cp[6:14]),
			serial:     binary.LittleEndian.Uint32(cp[14:18]),
			seq:        binary.LittleEndian.Uint32(cp[18:22]),
			lacing:     cp[27 : 27+nseg],
			body:       cp[27+nseg:],
		}, nil
	}
}

// logicalPages scopes an oggPageReader to one logical bitstream (its serial number, from its BOS
// page through its EOS page). Sibling streams in a multiplexed group are skipped, and a new BOS
// page arriving after the BOS group (or reusing the same serial) is pushed back so the next link in
// a chained stream starts cleanly even when the sender omitted an EOS flag.
type logicalPages struct {
	pages      *oggPageReader
	serial     uint32
	first      *oggPage
	seenNonBOS bool
	done       bool
}

func newLogicalPages(pages *oggPageReader, bos *oggPage) *logicalPages {
	return &logicalPages{pages: pages, serial: bos.serial, first: bos}
}

func (l *logicalPages) nextPage() (*oggPage, error) {
	if l.first != nil {
		pg := l.first
		l.first = nil
		if pg.isEOS() {
			l.done = true
		}
		return pg, nil
	}
	if l.done {
		return nil, io.EOF
	}
	for {
		pg, err := l.pages.nextPage()
		if err != nil {
			l.done = true
			return nil, err
		}
		if pg.isBOS() {
			if l.seenNonBOS || pg.serial == l.serial {
				l.pages.pushBack(pg)
				l.done = true
				return nil, io.EOF
			}
			// Another BOS page in the same multiplexed group (such as Ogg Skeleton).
			continue
		}
		l.seenNonBOS = true
		if pg.serial != l.serial {
			continue
		}
		if pg.isEOS() {
			l.done = true
		}
		return pg, nil
	}
}

// logicalPageReader exposes one logical bitstream's raw Ogg page bytes as an io.Reader for
// oggvorbis.NewReader. Because it stops at EOF as soon as the logical stream ends, oggvorbis never
// reads ahead into the next song of a chained Icecast stream. It also enforces packet-size bounds
// (oggMaxHeaderBytes for the three Vorbis header packets, oggMaxVorbisAudioPacket for audio
// packets) so a malformed stream with unbroken 255-byte lacing cannot make oggvorbis allocate or
// spin without bound.
type logicalPageReader struct {
	lp       *logicalPages
	buf      []byte
	pktsDone int
	pktBytes int
}

func (r *logicalPageReader) Read(p []byte) (int, error) {
	for len(r.buf) == 0 {
		pg, err := r.lp.nextPage()
		if err != nil {
			return 0, err
		}
		if pg.headerType&oggFlagContinued == 0 {
			r.pktBytes = 0
		}
		for _, l := range pg.lacing {
			r.pktBytes += int(l)
			limit := oggMaxVorbisAudioPacket
			if r.pktsDone < 3 {
				limit = oggMaxHeaderBytes
			}
			if r.pktBytes > limit {
				return 0, errors.New("vorbis: packet exceeds maximum allowed size")
			}
			if l < 255 {
				r.pktsDone++
				r.pktBytes = 0
			}
		}
		r.buf = pg.raw
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// oggLogical decodes one logical Ogg bitstream into interleaved stereo int16 samples at its own
// sample rate.
type oggLogical interface {
	readSamples() ([]int16, error)
	sampleRate() int
	channels() int
	codec() string
}

// oggSamples reads an Ogg Vorbis or Ogg Opus stream (including chained Icecast streams) as 16-bit
// stereo at speaker.Rate: what the WAV, MP3 and FLAC paths hand on (#928).
type oggSamples struct {
	pages       *oggPageReader
	contentType string
	cur         oggLogical
	rs          resampler
	out         []byte
	err         error
	channels    int    // channel count of the initial logical stream (for fetch.go's log)
	codec       string // codec name of the initial logical stream (for fetch.go's log)
}

func newOggSamples(r io.Reader, contentType string) (*oggSamples, error) {
	o := &oggSamples{
		pages:       &oggPageReader{r: r},
		contentType: contentType,
	}
	if err := o.openNext(true); err != nil {
		return nil, err
	}
	o.channels = o.cur.channels()
	o.codec = o.cur.codec()
	return o, nil
}

func (o *oggSamples) unplayableErr() error {
	ct := strings.TrimSpace(strings.SplitN(o.contentType, ";", 2)[0])
	if ct == "" {
		ct = "audio/ogg"
	}
	return unplayable{ct}
}

// openNext opens the next Vorbis or Opus logical bitstream from o.pages. At the start of a stream
// (initial), an Ogg container holding only codecs this device does not decode (Speex, Theora,
// multichannel Opus) becomes unplayable so the music library can still take it over. Across a chain
// boundary (Icecast moving to the next song), EOF ends the stream cleanly and trailing non-BOS
// pages from a sibling multiplexed track are skipped until the next BOS page arrives.
func (o *oggSamples) openNext(initial bool) error {
	sawBOS := false
	var unsupported error
	for {
		pg, err := o.pages.nextPage()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if initial {
					if unsupported != nil || sawBOS {
						return o.unplayableErr()
					}
					return errors.New("ogg: stream ended before a header page")
				}
				return io.EOF
			}
			return err
		}
		if !pg.isBOS() {
			if sawBOS {
				if initial {
					return o.unplayableErr()
				}
				return errors.New("ogg: chained stream switched to an unsupported codec")
			}
			if initial {
				return errors.New("ogg: stream did not begin with a header page")
			}
			// Trailing pages from a sibling multiplexed stream before the next chained link begins.
			continue
		}
		sawBOS = true
		pkt, ok := firstPacket(pg)
		if !ok {
			continue
		}
		var (
			dec  oggLogical
			derr error
		)
		switch {
		case len(pkt) >= 8 && string(pkt[:8]) == "OpusHead":
			dec, derr = newOpusLogical(newLogicalPages(o.pages, pg))
		case len(pkt) >= 7 && string(pkt[:7]) == "\x01vorbis":
			dec, derr = newVorbisLogical(newLogicalPages(o.pages, pg))
		default:
			// Another codec in the container (Ogg Skeleton, Speex, Theora, FLAC): in a multiplexed
			// group an audio BOS page may follow immediately, so keep reading BOS pages.
			continue
		}
		if derr != nil {
			if errors.Is(derr, errUnsupportedOggCodec) {
				unsupported = derr
				continue
			}
			return derr
		}
		o.cur = dec
		if o.rs.from != dec.sampleRate() || o.rs.to != speaker.Rate {
			o.rs = resampler{from: dec.sampleRate(), to: speaker.Rate}
		}
		return nil
	}
}

func (o *oggSamples) Read(p []byte) (int, error) {
	for len(o.out) == 0 {
		if o.err != nil {
			return 0, o.err
		}
		samples, err := o.cur.readSamples()
		if len(samples) > 0 {
			samples = o.rs.run(samples)
			if len(samples) > 0 {
				o.out = make([]byte, len(samples)*2)
				for i, s := range samples {
					binary.LittleEndian.PutUint16(o.out[i*2:], uint16(s))
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if nerr := o.openNext(false); nerr != nil {
					o.err = nerr
				}
				continue
			}
			o.err = err
		}
	}
	n := copy(p, o.out)
	o.out = o.out[n:]
	return n, nil
}

// vorbisLogical decodes one Ogg Vorbis logical bitstream with github.com/jfreymuth/oggvorbis,
// up-mixing mono to stereo and folding more than two channels to front-left and front-right.
type vorbisLogical struct {
	r    *oggvorbis.Reader
	rate int
	ch   int
	fbuf []float32
	err  error
}

func newVorbisLogical(lp *logicalPages) (_ *vorbisLogical, err error) {
	// Guard against panics on malformed network bitstreams, as flacstream.go does.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("vorbis: %v", p)
		}
	}()
	r, err := oggvorbis.NewReader(&logicalPageReader{lp: lp})
	if err != nil {
		return nil, fmt.Errorf("vorbis: %w", err)
	}
	ch, rate := r.Channels(), r.SampleRate()
	if ch < 1 || ch > mostOggChannels || rate < leastOggRate || rate > mostOggRate {
		return nil, fmt.Errorf("vorbis: unsupported format (%d Hz, %d ch)", rate, ch)
	}
	return &vorbisLogical{
		r:    r,
		rate: rate,
		ch:   ch,
		fbuf: make([]float32, 2048*ch),
	}, nil
}

func (v *vorbisLogical) sampleRate() int { return v.rate }
func (v *vorbisLogical) channels() int   { return v.ch }
func (v *vorbisLogical) codec() string   { return "ogg/vorbis" }

// vorbisRightChannel returns the index of the front-right channel in a Vorbis I (§4.3.9) frame of
// ch channels: channel 0 for mono, channel 2 for 3, 5, 6, 7 and 8 channels (where center sits at
// channel 1), and channel 1 for stereo and quad.
func vorbisRightChannel(ch int) int {
	switch ch {
	case 1:
		return 0
	case 3, 5, 6, 7, 8:
		return 2
	default:
		return 1
	}
}

func (v *vorbisLogical) readSamples() (out []int16, err error) {
	if v.err != nil {
		return nil, v.err
	}
	defer func() {
		if p := recover(); p != nil {
			v.err = fmt.Errorf("vorbis: %v", p)
			out, err = nil, v.err
		}
	}()
	n, rerr := v.r.Read(v.fbuf)
	if rerr != nil {
		v.err = rerr
	}
	frames := n / v.ch
	if frames == 0 {
		if v.err != nil {
			return nil, v.err
		}
		return nil, nil
	}
	rightCh := vorbisRightChannel(v.ch)
	samples := make([]int16, frames*2)
	for i := range frames {
		base := i * v.ch
		samples[i*2] = floatToInt16(v.fbuf[base])
		samples[i*2+1] = floatToInt16(v.fbuf[base+rightCh])
	}
	return samples, nil
}

// opusLogical decodes one Ogg Opus logical bitstream (RFC 7845) with github.com/pion/opus directly
// to 48 kHz interleaved stereo, applying pre-skip, Q7.8 output gain and EOS granule trimming.
type opusLogical struct {
	lp          *logicalPages
	dec         opus.Decoder
	ch          int
	preSkip     int
	gain        float32
	applyGain   bool
	fbuf        []float32
	partial     []byte
	discardCont bool
	oversized   bool
	hasLastSeq  bool
	lastSeq     uint32

	// Current page's packet queue and RFC 7845 granule tracking for EOS end-trimming.
	inPage       bool
	pkts         [][]byte
	pageEOS      bool
	pageGranule  uint64
	pageFrames   int
	hasBudget    bool
	eosBudget    uint64
	hasGranule   bool
	prevGranule  uint64
	sinceGranule uint64

	badPackets int
	err        error
}

func newOpusLogical(lp *logicalPages) (*opusLogical, error) {
	bos, err := lp.nextPage()
	if err != nil {
		return nil, fmt.Errorf("opus: reading identification header: %w", err)
	}
	head, ok := firstPacket(bos)
	if !ok || len(head) < 19 || string(head[:8]) != "OpusHead" {
		return nil, errors.New("opus: malformed OpusHead header")
	}
	// RFC 7845 §5.1.1: major version is the upper 4 bits (must be 0); version 0 is invalid.
	version := head[8]
	if version == 0 || version&0xF0 != 0 {
		return nil, fmt.Errorf("opus: unsupported Ogg Opus version %d", version)
	}
	ch := int(head[9])
	if ch < 1 {
		return nil, errors.New("opus: invalid channel count 0")
	}
	// pion/opus decodes single-stream mono or stereo (RFC 7845 channel mapping family 0).
	channelMap := head[18]
	if channelMap != 0 || ch > 2 {
		return nil, fmt.Errorf("%w: opus channel mapping %d (%d ch)", errUnsupportedOggCodec, channelMap, ch)
	}
	preSkip := int(binary.LittleEndian.Uint16(head[10:12]))
	rawGain := int16(binary.LittleEndian.Uint16(head[16:18]))
	gain := float32(1)
	if rawGain != 0 {
		// RFC 7845 §5.1: output gain is signed Q7.8 dB.
		gain = float32(math.Pow(10, float64(rawGain)/(20.0*256.0)))
	}

	// Opus always decodes to 48 kHz (speaker.Rate) regardless of the input sample rate noted in
	// OpusHead; asking pion/opus for 2 output channels up-mixes mono packets to stereo directly.
	dec, err := opus.NewDecoderWithOutput(speaker.Rate, speaker.Channels)
	if err != nil {
		return nil, fmt.Errorf("opus: %w", err)
	}
	o := &opusLogical{
		lp:         lp,
		dec:        dec,
		ch:         ch,
		preSkip:    preSkip,
		gain:       gain,
		applyGain:  rawGain != 0,
		fbuf:       make([]float32, opusMaxFrameSamples*speaker.Channels),
		hasLastSeq: true,
		lastSeq:    bos.seq,
	}
	if err := o.skipOpusTags(); err != nil {
		return nil, err
	}
	return o, nil
}

// skipOpusTags reads and validates the mandatory second packet ("OpusTags", RFC 7845 §5.2), which
// may span multiple Ogg pages when a station or file carries album art. Only the 8-byte signature
// is retained so large tags do not allocate megabytes on a small-RAM device.
func (o *opusLogical) skipOpusTags() error {
	var magic [8]byte
	got, total := 0, 0
	for {
		pg, err := o.lp.nextPage()
		if err != nil {
			return fmt.Errorf("opus: reading comment header: %w", err)
		}
		o.hasLastSeq, o.lastSeq = true, pg.seq
		off := 0
		for i, l := range pg.lacing {
			seg := pg.body[off : off+int(l)]
			off += int(l)
			if got < len(magic) {
				got += copy(magic[got:], seg)
			}
			total += int(l)
			if total > oggMaxHeaderBytes {
				return errors.New("opus: comment header too large")
			}
			if l < 255 {
				if got < len(magic) || string(magic[:]) != "OpusTags" {
					return errors.New("opus: missing OpusTags comment header")
				}
				// RFC 7845 §3 requires OpusTags to end its page, but queue any trailing audio
				// segments if a non-conformant encoder packed them onto the same page.
				if i+1 < len(pg.lacing) {
					o.queueSegments(pg.lacing[i+1:], pg.body[off:])
					o.beginPage(pg)
				}
				return nil
			}
		}
	}
}

func (o *opusLogical) sampleRate() int { return speaker.Rate }
func (o *opusLogical) channels() int   { return o.ch }
func (o *opusLogical) codec() string   { return "ogg/opus" }

func (o *opusLogical) queueSegments(lacing, body []byte) {
	off := 0
	for _, l := range lacing {
		seg := body[off : off+int(l)]
		off += int(l)
		if o.discardCont {
			if l < 255 {
				o.discardCont = false
			}
			continue
		}
		if !o.oversized {
			if len(o.partial)+len(seg) > oggMaxAudioPacket {
				o.partial = o.partial[:0]
				o.oversized = true
			} else {
				o.partial = append(o.partial, seg...)
			}
		}
		if l < 255 {
			if !o.oversized {
				pkt := make([]byte, len(o.partial))
				copy(pkt, o.partial)
				o.pkts = append(o.pkts, pkt)
			}
			o.partial = o.partial[:0]
			o.oversized = false
		}
	}
}

func (o *opusLogical) beginPage(pg *oggPage) {
	o.inPage = true
	o.pageEOS = pg.isEOS()
	o.pageGranule = pg.granule
	o.pageFrames = 0
	o.hasBudget = false
	if o.pageEOS && o.pageGranule != oggNoGranule {
		base := o.prevGranule + o.sinceGranule
		if o.pageGranule >= base {
			o.hasBudget = true
			o.eosBudget = o.pageGranule - base
		} else if o.hasGranule && o.pageGranule >= o.prevGranule {
			o.hasBudget = true
			o.eosBudget = 0
		}
	}
}

func (o *opusLogical) decodePacket(pkt []byte) (n int, err error) {
	defer func() {
		if p := recover(); p != nil {
			n, err = 0, fmt.Errorf("opus: %v", p)
		}
	}()
	return o.dec.DecodeToFloat32(pkt, o.fbuf)
}

func (o *opusLogical) readSamples() ([]int16, error) {
	for len(o.pkts) == 0 {
		if o.err != nil {
			return nil, o.err
		}
		if o.inPage {
			o.inPage = false
			if !o.pageEOS {
				if o.pageGranule != oggNoGranule {
					o.prevGranule = o.pageGranule
					o.hasGranule = true
					o.sinceGranule = 0
				} else {
					o.sinceGranule += uint64(o.pageFrames)
				}
			}
			o.pageFrames = 0
			o.hasBudget = false
			if o.pageEOS {
				o.err = io.EOF
				return nil, io.EOF
			}
		}
		pg, err := o.lp.nextPage()
		if err != nil {
			o.err = err
			return nil, err
		}
		continued := pg.headerType&oggFlagContinued != 0
		consecutive := !o.hasLastSeq || pg.seq == o.lastSeq+1
		o.hasLastSeq, o.lastSeq = true, pg.seq
		if !continued {
			o.discardCont = false
		}
		if len(o.partial) > 0 || o.oversized {
			if !continued || !consecutive {
				o.partial = o.partial[:0]
				o.oversized = false
				if continued {
					o.discardCont = true
				}
			}
		} else if continued {
			o.discardCont = true
		}
		o.queueSegments(pg.lacing, pg.body)
		o.beginPage(pg)
	}

	pkt := o.pkts[0]
	o.pkts = o.pkts[1:]
	if len(pkt) == 0 {
		return nil, nil
	}
	n, err := o.decodePacket(pkt)
	if err != nil {
		o.badPackets++
		if o.badPackets > mostOggErrors {
			o.err = fmt.Errorf("opus: %w", err)
			return nil, o.err
		}
		return nil, nil
	}
	o.badPackets = 0
	o.pageFrames += n

	if o.hasBudget {
		if uint64(n) > o.eosBudget {
			n = int(o.eosBudget)
		}
		o.eosBudget -= uint64(n)
	}
	start := 0
	if o.preSkip > 0 {
		skip := min(n, o.preSkip)
		start = skip
		o.preSkip -= skip
	}
	emit := n - start
	if emit <= 0 {
		return nil, nil
	}
	samples := make([]int16, emit*speaker.Channels)
	src := o.fbuf[start*speaker.Channels : n*speaker.Channels]
	if o.applyGain {
		for i, v := range src {
			samples[i] = floatToInt16(v * o.gain)
		}
	} else {
		for i, v := range src {
			samples[i] = floatToInt16(v)
		}
	}
	return samples, nil
}

// floatToInt16 clamps and rounds a float32 PCM sample in [-1, 1] to signed 16-bit PCM, mapping NaN
// safely to silence.
func floatToInt16(v float32) int16 {
	switch {
	case v >= 1:
		return 32767
	case v <= -1:
		return -32768
	case v > -1 && v < 1:
		return int16(math.Round(float64(v) * 32767))
	default:
		return 0
	}
}
