package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/pion/opus"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// buildOggPage assembles one RFC 3533 Ogg page with a valid CRC-32 carrying packets. Each packet
// must fit in the remaining lacing slots (at most 255 segments total on the page).
func buildOggPage(serial, seq uint32, headerType byte, granule uint64, packets [][]byte) []byte {
	var lacing []byte
	var body []byte
	for _, pkt := range packets {
		for off := 0; off < len(pkt); off += 255 {
			end := min(off+255, len(pkt))
			seg := pkt[off:end]
			lacing = append(lacing, byte(len(seg)))
			body = append(body, seg...)
		}
		// A packet whose length is an exact multiple of 255 (including 0) ends with a 0-byte lace.
		if len(pkt)%255 == 0 {
			lacing = append(lacing, 0)
		}
	}
	page := make([]byte, 27+len(lacing)+len(body))
	copy(page[0:4], "OggS")
	page[4] = 0
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:14], granule)
	binary.LittleEndian.PutUint32(page[14:18], serial)
	binary.LittleEndian.PutUint32(page[18:22], seq)
	page[26] = byte(len(lacing))
	copy(page[27:], lacing)
	copy(page[27+len(lacing):], body)
	binary.LittleEndian.PutUint32(page[22:26], oggCRC(page))
	return page
}

// buildMultiPagePacket splits a single large packet (such as an OpusTags header carrying album art)
// across multiple Ogg pages with oggFlagContinued set on each continuation page.
func buildMultiPagePacket(serial, startSeq uint32, pkt []byte, segsPerPage int) ([]byte, uint32) {
	var out []byte
	seq := startSeq
	var allSegs [][]byte
	for off := 0; off < len(pkt); off += 255 {
		end := min(off+255, len(pkt))
		allSegs = append(allSegs, pkt[off:end])
	}
	if len(pkt)%255 == 0 {
		allSegs = append(allSegs, nil)
	}
	for i := 0; i < len(allSegs); i += segsPerPage {
		end := min(i+segsPerPage, len(allSegs))
		chunkSegs := allSegs[i:end]
		var lacing, body []byte
		for _, s := range chunkSegs {
			lacing = append(lacing, byte(len(s)))
			body = append(body, s...)
		}
		var flags byte
		if i > 0 {
			flags = oggFlagContinued
		}
		granule := oggNoGranule
		if end == len(allSegs) {
			granule = 0
		}
		page := make([]byte, 27+len(lacing)+len(body))
		copy(page[0:4], "OggS")
		page[5] = flags
		binary.LittleEndian.PutUint64(page[6:14], granule)
		binary.LittleEndian.PutUint32(page[14:18], serial)
		binary.LittleEndian.PutUint32(page[18:22], seq)
		page[26] = byte(len(lacing))
		copy(page[27:], lacing)
		copy(page[27+len(lacing):], body)
		binary.LittleEndian.PutUint32(page[22:26], oggCRC(page))
		out = append(out, page...)
		seq++
	}
	return out, seq
}

// opusHeadPacket builds an RFC 7845 §5.1 OpusHead identification packet (mapping family 0).
func opusHeadPacket(channels uint8, preSkip uint16, inputRate uint32, outputGain int16) []byte {
	pkt := make([]byte, 19)
	copy(pkt[0:8], "OpusHead")
	pkt[8] = 1
	pkt[9] = channels
	binary.LittleEndian.PutUint16(pkt[10:12], preSkip)
	binary.LittleEndian.PutUint32(pkt[12:16], inputRate)
	binary.LittleEndian.PutUint16(pkt[16:18], uint16(outputGain))
	pkt[18] = 0
	return pkt
}

// opusTagsPacket builds an RFC 7845 §5.2 OpusTags comment packet, optionally padded with a large
// comment so multi-page header spanning can be exercised.
func opusTagsPacket(extraBytes int) []byte {
	vendor := "techo5-test"
	commentCount := uint32(0)
	if extraBytes > 0 {
		commentCount = 1
	}
	var b bytes.Buffer
	b.WriteString("OpusTags")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(vendor)))
	b.WriteString(vendor)
	_ = binary.Write(&b, binary.LittleEndian, commentCount)
	if extraBytes > 0 {
		_ = binary.Write(&b, binary.LittleEndian, uint32(extraBytes))
		b.Write(bytes.Repeat([]byte{'a'}, extraBytes))
	}
	return b.Bytes()
}

type oggOpusOpts struct {
	serial     uint32
	channels   int
	preSkip    uint16
	outputGain int16
	frames     int     // number of 20 ms Opus frames (960 samples/channel each)
	leftHz     float64 // sine frequency on left (or mono)
	rightHz    float64 // sine frequency on right (for stereo)
	amp        float64 // peak amplitude in (0, 1]
	eosGranule uint64  // 0 uses total encoded frames; >0 overrides the EOS page granule position
	omitEOS    bool
	extraTags  int // extra comment bytes to force multi-page OpusTags
}

// buildOggOpus encodes a valid Ogg Opus stream in pure Go using pion/opus's encoder.
func buildOggOpus(t *testing.T, opt oggOpusOpts) []byte {
	t.Helper()
	if opt.channels == 0 {
		opt.channels = 2
	}
	if opt.frames == 0 {
		opt.frames = 60 // 1.2 s at 48 kHz
	}
	if opt.leftHz == 0 {
		opt.leftHz = 440
	}
	if opt.rightHz == 0 {
		opt.rightHz = 880
	}
	if opt.amp == 0 {
		opt.amp = 0.4
	}
	enc, err := opus.NewEncoder(
		opus.WithSampleRate(speaker.Rate),
		opus.WithChannels(opt.channels),
		opus.WithBitrate(64000),
	)
	if err != nil {
		t.Fatal(err)
	}

	const frameSamples = 960 // 20 ms at 48 kHz
	in := make([]float32, frameSamples*opt.channels)
	pktBuf := make([]byte, 1276)
	var pkts [][]byte
	for f := range opt.frames {
		for i := range frameSamples {
			pos := float64(f*frameSamples + i)
			l := float32(opt.amp * math.Sin(2*math.Pi*opt.leftHz*pos/speaker.Rate))
			if opt.channels == 1 {
				in[i] = l
			} else {
				r := float32(opt.amp * math.Sin(2*math.Pi*opt.rightHz*pos/speaker.Rate))
				in[i*2] = l
				in[i*2+1] = r
			}
		}
		n, err := enc.EncodeFloat32(in, pktBuf)
		if err != nil {
			t.Fatal(err)
		}
		pkts = append(pkts, append([]byte(nil), pktBuf[:n]...))
	}

	var out []byte
	seq := uint32(0)
	out = append(out, buildOggPage(opt.serial, seq, oggFlagBOS, 0, [][]byte{
		opusHeadPacket(uint8(opt.channels), opt.preSkip, speaker.Rate, opt.outputGain),
	})...)
	seq++

	tags := opusTagsPacket(opt.extraTags)
	if opt.extraTags > 0 {
		var tagPages []byte
		tagPages, seq = buildMultiPagePacket(opt.serial, seq, tags, 8)
		out = append(out, tagPages...)
	} else {
		out = append(out, buildOggPage(opt.serial, seq, 0, 0, [][]byte{tags})...)
		seq++
	}

	const pktsPerPage = 10
	var granule uint64
	for i := 0; i < len(pkts); i += pktsPerPage {
		end := min(i+pktsPerPage, len(pkts))
		granule += uint64((end - i) * frameSamples)
		flags := byte(0)
		g := granule
		if end == len(pkts) {
			if !opt.omitEOS {
				flags = oggFlagEOS
			}
			if opt.eosGranule > 0 {
				g = opt.eosGranule
			}
		}
		out = append(out, buildOggPage(opt.serial, seq, flags, g, pkts[i:end])...)
		seq++
	}
	return out
}

// vorbisBits packs LSB-first bitfields as Vorbis I specifies for its setup header.
type vorbisBits struct {
	buf []byte
	cur byte
	n   uint
}

func (b *vorbisBits) put(v uint32, bits uint) {
	for i := range bits {
		if (v>>i)&1 != 0 {
			b.cur |= 1 << b.n
		}
		b.n++
		if b.n == 8 {
			b.buf = append(b.buf, b.cur)
			b.cur, b.n = 0, 0
		}
	}
}

func (b *vorbisBits) bytes() []byte {
	if b.n > 0 {
		b.buf = append(b.buf, b.cur)
		b.cur, b.n = 0, 0
	}
	return b.buf
}

// buildMinimalOggVorbis constructs a valid, spec-compliant Ogg Vorbis I stream in pure Go (no
// external tools needed) with short 64-sample blocks (32 samples per packet after overlap priming)
// so Vorbis header parsing, mono up-mixing, resampling and chaining run unconditionally.
func buildMinimalOggVorbis(serial uint32, rate uint32, channels uint8, audioPackets int, omitEOS bool) []byte {
	// Packet 1: Identification header (Vorbis I §4.2.2).
	id := make([]byte, 30)
	id[0] = 1
	copy(id[1:7], "vorbis")
	binary.LittleEndian.PutUint32(id[7:11], 0) // version 0
	id[11] = channels
	binary.LittleEndian.PutUint32(id[12:16], rate)
	id[28] = (8 << 4) | 6 // blocksize_0 = 64, blocksize_1 = 256
	id[29] = 1            // framing flag

	// Packet 2: Comment header (Vorbis I §4.2.3).
	comment := make([]byte, 16)
	comment[0] = 3
	copy(comment[1:7], "vorbis")
	comment[15] = 1 // framing flag

	// Packet 3: Setup header (Vorbis I §4.2.4): 1 two-symbol codebook, 1 floor1, 1 residue0, 1 mapping, 1 short mode.
	var sb vorbisBits
	sb.put(5, 8)
	for _, c := range []byte("vorbis") {
		sb.put(uint32(c), 8)
	}
	// Codebooks (1 codebook, dim 1, 2 entries of length 1, lookup_type 0).
	sb.put(0, 8)
	sb.put(0x564342, 24)
	sb.put(1, 16)
	sb.put(2, 24)
	sb.put(0, 1) // unordered
	sb.put(0, 1) // not sparse
	sb.put(0, 5) // entry 0 length = 1
	sb.put(0, 5) // entry 1 length = 1
	sb.put(0, 4) // lookup_type 0
	// Time domain transforms (1 placeholder).
	sb.put(0, 6)
	sb.put(0, 16)
	// Floors (1 Floor 1 with 1 partition, 1 class, multiplier 1, rangebits 2, X = [0, 4, 1]).
	sb.put(0, 6)
	sb.put(1, 16)
	sb.put(1, 5) // partitions = 1
	sb.put(0, 4) // partition_class_list[0] = 0
	sb.put(0, 3) // class_dimensions[0] = 1
	sb.put(0, 2) // class_subclasses[0] = 0
	sb.put(1, 8) // subclass_books[0][0] = book 0
	sb.put(0, 2) // multiplier = 1
	sb.put(2, 4) // rangebits = 2
	sb.put(1, 2) // X[2] = 1
	// Residues (1 Residue 0 covering 0..32 with partition size 16 and no coded passes).
	sb.put(0, 6)
	sb.put(0, 16)
	sb.put(0, 24)  // begin = 0
	sb.put(32, 24) // end = 32
	sb.put(15, 24) // partition_size = 16
	sb.put(0, 6)   // classifications = 1
	sb.put(0, 8)   // classbook = 0
	sb.put(0, 3)   // cascade low_bits = 0
	sb.put(0, 1)   // cascade bitflag = 0
	// Mappings (1 Mapping 0 with 1 submap, no coupling).
	sb.put(0, 6)
	sb.put(0, 16)
	sb.put(0, 1) // submaps = 1
	sb.put(0, 1) // coupling_steps = 0
	sb.put(0, 2) // reserved
	sb.put(0, 8) // submap reserved
	sb.put(0, 8) // submap floor = 0
	sb.put(0, 8) // submap residue = 0
	// Modes (1 short-block mode 0).
	sb.put(0, 6)
	sb.put(0, 1)  // blockflag = 0
	sb.put(0, 16) // windowtype = 0
	sb.put(0, 16) // transformtype = 0
	sb.put(0, 8)  // mapping = 0
	sb.put(1, 1)  // framing flag
	setup := sb.bytes()

	var out []byte
	seq := uint32(0)
	out = append(out, buildOggPage(serial, seq, oggFlagBOS, 0, [][]byte{id})...)
	seq++
	out = append(out, buildOggPage(serial, seq, 0, 0, [][]byte{comment, setup})...)
	seq++

	// Audio packets: packet_type=0 (1 bit), mode=0 (0 bits), floor1 nonzero=0 per channel (1 bit each).
	audioPkt := []byte{0x00}
	const pktsPerPage = 100
	var produced uint64
	for i := 0; i < audioPackets; i += pktsPerPage {
		end := min(i+pktsPerPage, audioPackets)
		pkts := make([][]byte, end-i)
		for j := range pkts {
			pkts[j] = audioPkt
		}
		// The first Vorbis audio packet only primes overlap-add and yields 0 samples; every packet
		// after yields blocksize_0/2 = 32 samples.
		if end > 1 {
			produced = uint64(end-1) * 32
		}
		flags := byte(0)
		if end == audioPackets && !omitEOS {
			flags = oggFlagEOS
		}
		out = append(out, buildOggPage(serial, seq, flags, produced, pkts)...)
		seq++
	}
	return out
}

// pcmRMS is the root-mean-square amplitude of S16_LE PCM bytes.
func pcmRMS(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := range n {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

// An Ogg Opus station plays stereo and mono across every Icecast Ogg content type and by "OggS"
// capture pattern alone, at 48 kHz stereo S16_LE (#928).
func TestAnOggOpusStreamIsDecodedStereoAndMono(t *testing.T) {
	stereo := buildOggOpus(t, oggOpusOpts{serial: 1, channels: 2, frames: 55, leftHz: 440, rightHz: 880})
	for _, ct := range []string{"audio/ogg", "application/ogg", "audio/opus", "audio/ogg; codecs=opus", ""} {
		t.Run("stereo/"+ct, func(t *testing.T) {
			src, err := served(t, stereo, ct)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := src.(*oggSamples); !ok {
				t.Fatalf("an Ogg Opus stream was read as %T", src)
			}
			pcm, err := io.ReadAll(src)
			if err != nil {
				t.Fatal(err)
			}
			if len(pcm)%(speaker.Channels*2) != 0 {
				t.Fatalf("%d bytes is not whole stereo frames", len(pcm))
			}
			frames := len(pcm) / 4
			if want := 55 * 960; frames != want {
				t.Errorf("got %d frames, want %d", frames, want)
			}
			if loud := loudFrames(pcm); loud < frames/4 {
				t.Errorf("only %d loud frames in %d: that is silence", loud, frames)
			}
			// Stereo left (440 Hz) and right (880 Hz) must stay distinct, not collapsed to mono.
			diff := 0
			for i := 0; i+3 < len(pcm); i += 4 {
				l := int16(binary.LittleEndian.Uint16(pcm[i:]))
				r := int16(binary.LittleEndian.Uint16(pcm[i+2:]))
				if l != r {
					diff++
				}
			}
			if diff < frames/2 {
				t.Errorf("stereo channels collapsed: only %d of %d frames differed", diff, frames)
			}
		})
	}

	t.Run("mono up-mixed", func(t *testing.T) {
		mono := buildOggOpus(t, oggOpusOpts{serial: 2, channels: 1, frames: 55, leftHz: 440})
		src, err := served(t, mono, "audio/opus")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		frames := len(pcm) / 4
		if want := 55 * 960; frames != want {
			t.Fatalf("got %d frames, want %d", frames, want)
		}
		if loud := loudFrames(pcm); loud < frames/4 {
			t.Errorf("only %d loud frames in %d: that is silence", loud, frames)
		}
		for i := 0; i+3 < len(pcm); i += 4 {
			l := int16(binary.LittleEndian.Uint16(pcm[i:]))
			r := int16(binary.LittleEndian.Uint16(pcm[i+2:]))
			if l != r {
				t.Fatalf("mono frame %d differed across channels: L=%d R=%d", i/4, l, r)
			}
		}
	})
}

// Ogg Opus honors RFC 7845 pre-skip, EOS granule end-trimming and Q7.8 output gain (#928).
func TestOggOpusPreSkipOutputGainAndEOSTrimming(t *testing.T) {
	// 10 frames = 9600 samples; preSkip = 312; eosGranule = 9000 => 9000 - 312 = 8688 frames.
	trimmed := buildOggOpus(t, oggOpusOpts{serial: 10, channels: 2, preSkip: 312, frames: 10, eosGranule: 9000})
	src, err := DecodeStream(bufio.NewReader(bytes.NewReader(trimmed)), "audio/ogg")
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := io.ReadAll(src)
	if err != nil {
		t.Fatal(err)
	}
	if frames := len(pcm) / 4; frames != 8688 {
		t.Errorf("pre-skip + EOS trim gave %d frames, want 8688", frames)
	}

	// Output gain: +6 dB (~2x) vs 0 dB vs -6 dB (~0.5x) on a quiet signal that will not clip.
	rmsFor := func(gainDB int16) float64 {
		data := buildOggOpus(t, oggOpusOpts{serial: 11, channels: 1, frames: 20, amp: 0.18, outputGain: gainDB * 256})
		s, err := DecodeStream(bufio.NewReader(bytes.NewReader(data)), "audio/opus")
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(s)
		if err != nil {
			t.Fatal(err)
		}
		return pcmRMS(out)
	}
	base := rmsFor(0)
	up := rmsFor(6)
	down := rmsFor(-6)
	if ratio := up / base; ratio < 1.8 || ratio > 2.2 {
		t.Errorf("+6 dB output gain gave %.2fx RMS (base %.0f, up %.0f), want ~2.0x", ratio, base, up)
	}
	if ratio := down / base; ratio < 0.45 || ratio > 0.55 {
		t.Errorf("-6 dB output gain gave %.2fx RMS (base %.0f, down %.0f), want ~0.5x", ratio, base, down)
	}
}

// An OpusTags comment header spanning multiple Ogg pages (such as embedded album art) is skipped
// cleanly without losing the audio after it (#928).
func TestOggOpusMultiPageCommentHeader(t *testing.T) {
	data := buildOggOpus(t, oggOpusOpts{serial: 12, channels: 2, frames: 25, extraTags: 12000})
	src, err := DecodeStream(bufio.NewReader(bytes.NewReader(data)), "audio/ogg")
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := io.ReadAll(src)
	if err != nil {
		t.Fatal(err)
	}
	if frames := len(pcm) / 4; frames != 25*960 {
		t.Errorf("got %d frames after multi-page OpusTags, want %d", frames, 25*960)
	}
	if loud := loudFrames(pcm); loud < 25*960/4 {
		t.Errorf("only %d loud frames after multi-page OpusTags", loud)
	}
}

// Chained Ogg streams — a new logical bitstream per song, as Icecast radio sends — keep playing
// across the boundary whether or not the outgoing song sent an EOS flag, and even when the next
// link changes codec or sample rate (#928).
func TestChainedOggStreamsPlayAcrossBoundaries(t *testing.T) {
	t.Run("Opus to Opus with EOS", func(t *testing.T) {
		song1 := buildOggOpus(t, oggOpusOpts{serial: 1001, channels: 2, frames: 20, preSkip: 120, leftHz: 440, rightHz: 440})
		song2 := buildOggOpus(t, oggOpusOpts{serial: 1002, channels: 1, frames: 25, preSkip: 200, leftHz: 660})
		chained := append(append([]byte(nil), song1...), song2...)

		src, err := served(t, chained, "audio/ogg")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		want := (20*960 - 120) + (25*960 - 200)
		if frames := len(pcm) / 4; frames != want {
			t.Errorf("chained Opus gave %d frames, want %d", frames, want)
		}
		if loud := loudFrames(pcm); loud < want/4 {
			t.Errorf("chained Opus had only %d loud frames out of %d", loud, want)
		}
	})

	t.Run("Opus to Opus without EOS", func(t *testing.T) {
		song1 := buildOggOpus(t, oggOpusOpts{serial: 2001, channels: 2, frames: 15, omitEOS: true})
		song2 := buildOggOpus(t, oggOpusOpts{serial: 2002, channels: 2, frames: 15})
		chained := append(append([]byte(nil), song1...), song2...)

		src, err := DecodeStream(bufio.NewReader(bytes.NewReader(chained)), "audio/ogg")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		if want := 30 * 960; len(pcm)/4 != want {
			t.Errorf("chained Opus without EOS gave %d frames, want %d", len(pcm)/4, want)
		}
	})

	t.Run("Vorbis 44.1 kHz to Vorbis 48 kHz", func(t *testing.T) {
		// 1001 packets => 1000 * 32 = 32000 input frames per link.
		song1 := buildMinimalOggVorbis(3001, 44100, 2, 1001, false)
		song2 := buildMinimalOggVorbis(3002, 48000, 1, 1001, false)
		chained := append(append([]byte(nil), song1...), song2...)

		src, err := served(t, chained, "audio/vorbis")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		// Song 1 resampled from 44.1 kHz (~34830 frames) + Song 2 at 48 kHz (32000 frames) = ~66830.
		want := 32000*speaker.Rate/44100 + 32000
		if frames := len(pcm) / 4; frames < want-300 || frames > want+300 {
			t.Errorf("chained Vorbis gave %d frames, want about %d", frames, want)
		}
	})

	t.Run("Vorbis 44.1 kHz to Opus 48 kHz", func(t *testing.T) {
		song1 := buildMinimalOggVorbis(4001, 44100, 2, 501, false) // 16000 @ 44.1 kHz => ~17415 @ 48 kHz
		song2 := buildOggOpus(t, oggOpusOpts{serial: 4002, channels: 2, frames: 20})
		chained := append(append([]byte(nil), song1...), song2...)

		src, err := DecodeStream(bufio.NewReader(bytes.NewReader(chained)), "application/ogg")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		want := 16000*speaker.Rate/44100 + 20*960
		if frames := len(pcm) / 4; frames < want-300 || frames > want+300 {
			t.Errorf("Vorbis->Opus chain gave %d frames, want about %d", frames, want)
		}
	})
}

// An Ogg Vorbis stream is decoded, up-mixed from mono and resampled from 44.1 kHz or 22.05 kHz to
// the speaker's 48 kHz (#928).
func TestAnOggVorbisStreamIsDecodedAndResampled(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rate     uint32
		channels uint8
		ct       string
	}{
		{"48 kHz stereo", 48000, 2, "audio/vorbis"},
		{"44.1 kHz stereo", 44100, 2, "audio/ogg"},
		{"22.05 kHz mono by magic", 22050, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 1001 packets => 32000 frames at tc.rate.
			data := buildMinimalOggVorbis(5001, tc.rate, tc.channels, 1001, false)
			src, err := served(t, data, tc.ct)
			if err != nil {
				t.Fatal(err)
			}
			pcm, err := io.ReadAll(src)
			if err != nil {
				t.Fatal(err)
			}
			if len(pcm)%4 != 0 {
				t.Fatalf("%d bytes is not whole stereo frames", len(pcm))
			}
			want := int(int64(32000) * int64(speaker.Rate) / int64(tc.rate))
			if frames := len(pcm) / 4; frames < want-300 || frames > want+300 {
				t.Errorf("got %d frames, want about %d", frames, want)
			}
		})
	}

	// When ffmpeg is installed on the host, also decode a real 440 Hz Ogg Vorbis tone (single and
	// chained) to confirm non-silence audio through oggvorbis.
	t.Run("ffmpeg tone", func(t *testing.T) {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			t.Skip("ffmpeg is not installed")
		}
		encode := func(freq int) []byte {
			cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
				"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=44100:duration=1", freq),
				"-ac", "2", "-c:a", "libvorbis", "-f", "ogg", "pipe:1")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("ffmpeg libvorbis: %v", err)
			}
			return out
		}
		chained := append(encode(440), encode(660)...)
		src, err := served(t, chained, "audio/ogg")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		frames := len(pcm) / 4
		if frames < 2*speaker.Rate-2000 || frames > 2*speaker.Rate+2000 {
			t.Errorf("two 1-second 44.1 kHz Vorbis songs gave %d frames at 48 kHz", frames)
		}
		if loud := loudFrames(pcm); loud < frames/4 {
			t.Errorf("only %d loud frames in %d: that is silence", loud, frames)
		}
	})
}

// Leading garbage (including a false "OggS" with a bad CRC) and a corrupted page mid-stream are
// stepped over on live radio, while pure garbage labeled audio/ogg gives up instead of scanning
// forever (#928).
func TestOggResyncAndGarbageBound(t *testing.T) {
	t.Run("resync past leading garbage and mid-stream corrupt page", func(t *testing.T) {
		valid := buildOggOpus(t, oggOpusOpts{serial: 6001, channels: 2, frames: 40})
		// Build a false "OggS" header with a bogus CRC in front.
		junk := append([]byte("junk before stream OggS\x00\x02"), make([]byte, 40)...)
		withJunk := append(junk, valid...)

		src, err := served(t, withJunk, "audio/ogg")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		if frames := len(pcm) / 4; frames != 40*960 {
			t.Errorf("after leading garbage got %d frames, want %d", frames, 40*960)
		}

		// Corrupt one byte in the middle of the third page (first audio page) so its CRC fails;
		// the remaining audio pages must still play.
		corrupt := append([]byte(nil), valid...)
		// Find the 3rd "OggS" (BOS = 1st, OpusTags = 2nd, first audio page = 3rd).
		off := 0
		for range 2 {
			idx := bytes.Index(corrupt[off+4:], oggCapture)
			if idx < 0 {
				t.Fatal("expected at least 3 pages")
			}
			off += 4 + idx
		}
		corrupt[off+28] ^= 0xFF
		src, err = DecodeStream(bufio.NewReader(bytes.NewReader(corrupt)), "audio/ogg")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(src)
		if err != nil {
			t.Fatal(err)
		}
		if frames := len(got) / 4; frames != 30*960 {
			t.Errorf("after one corrupted audio page got %d frames, want %d", frames, 30*960)
		}
	})

	t.Run("garbage labeled audio/ogg ends", func(t *testing.T) {
		junk := make([]byte, oggSyncMost+4096)
		if _, err := served(t, junk, "audio/ogg"); err == nil {
			t.Error("a quarter megabyte of zeros was taken for Ogg")
		}
	})
}

// Unsupported Ogg codecs (Speex, Theora, multichannel Opus) and formats the device still does not
// decode (AAC, HLS) are refused as unplayable so the music library hand-off still triggers (#928).
func TestUnsupportedOggAndOtherFormatsRemainUnplayable(t *testing.T) {
	speexBOS := buildOggPage(7001, 0, oggFlagBOS, 0, [][]byte{[]byte("Speex   1.2.0\x00\x00\x00")})
	speexData := append(speexBOS, buildOggPage(7001, 1, oggFlagEOS, 320, [][]byte{{1, 2, 3}})...)

	theoraBOS := buildOggPage(7002, 0, oggFlagBOS, 0, [][]byte{[]byte("\x80theora\x03\x02\x01")})
	theoraData := append(theoraBOS, buildOggPage(7002, 1, oggFlagEOS, 0, [][]byte{{0}})...)

	// 6-channel Opus (channel mapping family 1), which pion/opus does not decode.
	multiOpusHead := make([]byte, 27)
	copy(multiOpusHead[0:8], "OpusHead")
	multiOpusHead[8] = 1
	multiOpusHead[9] = 6
	multiOpusHead[18] = 1
	multiOpusHead[19] = 4 // streams
	multiOpusHead[20] = 2 // coupled
	multiOpusData := append(
		buildOggPage(7003, 0, oggFlagBOS, 0, [][]byte{multiOpusHead}),
		buildOggPage(7003, 1, oggFlagEOS, 0, [][]byte{opusTagsPacket(0)})...,
	)

	for _, tc := range []struct {
		name string
		body []byte
		ct   string
		want string
	}{
		{"Ogg Speex", speexData, "audio/ogg", "audio/ogg"},
		{"Ogg Theora", theoraData, "application/ogg", "application/ogg"},
		{"multichannel Ogg Opus", multiOpusData, "audio/opus", "audio/opus"},
		{"AAC ADTS", []byte{0xFF, 0xF1, 0x50, 0x80, 0, 0, 0, 0}, "audio/aac", "audio/aac"},
		{"AAC+", []byte{0xFF, 0xF1, 0x50, 0x80, 0, 0, 0, 0}, "audio/aacp", "audio/aacp"},
		{"HLS playlist", []byte("#EXTM3U\n#EXT-X-VERSION:3\n"), "application/vnd.apple.mpegurl", "application/vnd.apple.mpegurl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := served(t, tc.body, tc.ct)
			if err == nil {
				t.Fatalf("%s was accepted", tc.name)
			}
			if !IsUnplayable(err) {
				t.Errorf("%s failed with %v, want unplayable", tc.name, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s refusal %q does not name %q", tc.name, err, tc.want)
			}
		})
	}
}

// Fetch and decode handle fetched Ogg Opus and Ogg Vorbis files (including by "OggS" magic alone),
// returning mono samples at speaker.Rate (#928).
func TestFetchDecodesOggOpusAndOggVorbis(t *testing.T) {
	t.Run("Ogg Opus over HTTP", func(t *testing.T) {
		body := buildOggOpus(t, oggOpusOpts{serial: 8001, channels: 2, frames: 30, leftHz: 440, rightHz: 440})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "audio/ogg; codecs=opus")
			w.Write(body)
		}))
		defer srv.Close()

		samples, rate, err := Fetch(context.Background(), srv.URL+"/chime.opus")
		if err != nil {
			t.Fatal(err)
		}
		if rate != speaker.Rate {
			t.Errorf("rate = %d, want %d", rate, speaker.Rate)
		}
		if want := 30 * 960; len(samples) != want {
			t.Errorf("got %d mono samples, want %d", len(samples), want)
		}
		loud := 0
		for _, s := range samples {
			if s > 1000 || s < -1000 {
				loud++
			}
		}
		if loud < len(samples)/4 {
			t.Errorf("only %d loud mono samples in %d: that is silence", loud, len(samples))
		}
	})

	t.Run("Ogg Vorbis 44.1 kHz by magic", func(t *testing.T) {
		body := buildMinimalOggVorbis(8002, 44100, 2, 1001, false)
		samples, rate, err := decode(body, "", "http://example.test/chime.ogg")
		if err != nil {
			t.Fatal(err)
		}
		if rate != speaker.Rate {
			t.Errorf("rate = %d, want %d", rate, speaker.Rate)
		}
		want := 32000 * speaker.Rate / 44100
		if len(samples) < want-300 || len(samples) > want+300 {
			t.Errorf("got %d mono samples, want about %d", len(samples), want)
		}
	})
}

// Vorbis I §4.3.9 places center at channel 1 and front-right at channel 2 for 3, 5, 6, 7 and 8
// channels, and front-right at channel 1 for stereo and quad.
func TestVorbisRightChannelMapping(t *testing.T) {
	want := map[int]int{
		1: 0,
		2: 1,
		3: 2,
		4: 1,
		5: 2,
		6: 2,
		7: 2,
		8: 2,
	}
	for ch, w := range want {
		if got := vorbisRightChannel(ch); got != w {
			t.Errorf("vorbisRightChannel(%d) = %d, want %d", ch, got, w)
		}
	}
}

// A fresh Opus page with oggFlagContinued cleared resets discardCont after a lost continuation so
// the first packet of the fresh page is decoded instead of dropped.
func TestOpusFreshPageClearsDiscardCont(t *testing.T) {
	enc, err := opus.NewEncoder(
		opus.WithSampleRate(speaker.Rate),
		opus.WithChannels(2),
		opus.WithBitrate(64000),
	)
	if err != nil {
		t.Fatal(err)
	}
	const frameSamples = 960
	in := make([]float32, frameSamples*2)
	for i := range frameSamples {
		v := float32(0.4 * math.Sin(2*math.Pi*440*float64(i)/speaker.Rate))
		in[i*2], in[i*2+1] = v, v
	}
	pktBuf := make([]byte, 1276)
	n, err := enc.EncodeFloat32(in, pktBuf)
	if err != nil {
		t.Fatal(err)
	}
	pkt := append([]byte(nil), pktBuf[:n]...)

	const serial = 9001
	var stream []byte
	stream = append(stream, buildOggPage(serial, 0, oggFlagBOS, 0, [][]byte{
		opusHeadPacket(2, 0, speaker.Rate, 0),
	})...)
	stream = append(stream, buildOggPage(serial, 1, 0, 0, [][]byte{opusTagsPacket(0)})...)

	// Page 2: continued page whose lacing is all 255-byte segments (unterminated continuation),
	// leaving discardCont set when queueSegments returns.
	broken := make([]byte, 27+2+510)
	copy(broken[0:4], "OggS")
	broken[5] = oggFlagContinued
	binary.LittleEndian.PutUint64(broken[6:14], oggNoGranule)
	binary.LittleEndian.PutUint32(broken[14:18], serial)
	binary.LittleEndian.PutUint32(broken[18:22], 2)
	broken[26] = 2
	broken[27], broken[28] = 255, 255
	binary.LittleEndian.PutUint32(broken[22:26], oggCRC(broken))
	stream = append(stream, broken...)

	// Page 3: fresh page (continued flag cleared) holding one valid Opus packet.
	stream = append(stream, buildOggPage(serial, 3, oggFlagEOS, frameSamples, [][]byte{pkt})...)

	src, err := newOggSamples(bytes.NewReader(stream), "audio/ogg")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(src)
	if err != nil {
		t.Fatal(err)
	}
	if frames := len(got) / 4; frames != frameSamples {
		t.Fatalf("got %d frames after fresh page following lost continuation, want %d", frames, frameSamples)
	}
}

// buildUnfinishedOggPage constructs one valid-CRC Ogg page whose lacing consists solely of 255-byte
// segments (an unfinished packet continuing onto the next page).
func buildUnfinishedOggPage(serial, seq uint32, headerType byte, segs int) []byte {
	bodyLen := segs * 255
	page := make([]byte, 27+segs+bodyLen)
	copy(page[0:4], "OggS")
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:14], oggNoGranule)
	binary.LittleEndian.PutUint32(page[14:18], serial)
	binary.LittleEndian.PutUint32(page[18:22], seq)
	page[26] = byte(segs)
	for i := range segs {
		page[27+i] = 255
	}
	binary.LittleEndian.PutUint32(page[22:26], oggCRC(page))
	return page
}

// Vorbis logicalPageReader rejects header packets continuing past oggMaxHeaderBytes and audio
// packets continuing past oggMaxVorbisAudioPacket.
func TestVorbisPacketBounds(t *testing.T) {
	t.Run("header packet past oggMaxHeaderBytes fails", func(t *testing.T) {
		const serial = 9010
		id := make([]byte, 30)
		id[0] = 1
		copy(id[1:7], "vorbis")
		id[11] = 2
		binary.LittleEndian.PutUint32(id[12:16], 44100)
		id[28] = (8 << 4) | 6
		id[29] = 1

		var stream bytes.Buffer
		stream.Write(buildOggPage(serial, 0, oggFlagBOS, 0, [][]byte{id}))
		// Unbroken continuation pages for packet 2 (comment header) exceeding oggMaxHeaderBytes.
		pagesNeeded := oggMaxHeaderBytes/(255*255) + 2
		for i := range pagesNeeded {
			flags := byte(oggFlagContinued)
			if i == 0 {
				flags = 0
			}
			stream.Write(buildUnfinishedOggPage(serial, uint32(1+i), flags, 255))
		}

		_, err := newOggSamples(&stream, "audio/ogg")
		if err == nil || !strings.Contains(err.Error(), "maximum allowed size") {
			t.Fatalf("oversized Vorbis header: got %v, want maximum allowed size error", err)
		}
	})

	t.Run("audio packet past oggMaxVorbisAudioPacket fails", func(t *testing.T) {
		const serial = 9011
		var stream bytes.Buffer
		stream.Write(buildMinimalOggVorbis(serial, 44100, 2, 0, true))
		// Unbroken audio packet pages exceeding oggMaxVorbisAudioPacket.
		pagesNeeded := oggMaxVorbisAudioPacket/(255*255) + 2
		for i := range pagesNeeded {
			flags := byte(oggFlagContinued)
			if i == 0 {
				flags = 0
			}
			stream.Write(buildUnfinishedOggPage(serial, uint32(2+i), flags, 255))
		}

		// oggvorbis reads the first audio packet as it opens, so the bound may stop the stream on
		// opening or on the first read: either way it must stop with the size error.
		src, err := newOggSamples(&stream, "audio/ogg")
		if err == nil {
			_, err = io.ReadAll(src)
		}
		if err == nil || !strings.Contains(err.Error(), "maximum allowed size") {
			t.Fatalf("oversized Vorbis audio packet: got %v, want maximum allowed size error", err)
		}
	})
}

// oggPageReader bounds total CRC-32 work spent resyncing across crafted overlapping "OggS"
// candidates claiming ~65 KB pages, failing the stream well below oggSyncMost bytes scanned.
func TestOggResyncCRCBound(t *testing.T) {
	// Pack fake "OggS" version-0 headers claiming 255 segments of 255 bytes each (~65 KB per page),
	// with invalid CRCs, inside a buffer smaller than oggSyncMost.
	fake := make([]byte, 27+255)
	copy(fake[0:4], "OggS")
	fake[4] = 0
	fake[26] = 255
	for i := 27; i < len(fake); i++ {
		fake[i] = 255
	}
	var crafted bytes.Buffer
	for range 80 {
		crafted.Write(fake)
	}
	// Pad enough trailing bytes so every candidate's full ~65 KB page fits in the buffer.
	crafted.Write(make([]byte, 255*255+512))
	if crafted.Len() >= oggSyncMost {
		t.Fatalf("test fixture size %d must stay below oggSyncMost (%d)", crafted.Len(), oggSyncMost)
	}

	pr := &oggPageReader{r: &crafted}
	_, err := pr.nextPage()
	if err == nil || !strings.Contains(err.Error(), "too many invalid Ogg pages") {
		t.Fatalf("crafted resync flood: got %v, want resync CRC limit error", err)
	}
	if pr.resyncCRC < oggResyncCRCMost {
		t.Errorf("resyncCRC = %d, expected at least %d", pr.resyncCRC, oggResyncCRCMost)
	}
}
