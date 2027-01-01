package sendspin

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	flac "github.com/tphakala/go-flac"
	"github.com/tphakala/go-flac/pcm"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

const (
	// maxFLACBuffer bounds buffered stream bytes so an unauthenticated peer sending garbage without a
	// valid frame cannot grow memory without limit.
	maxFLACBuffer = 1 << 20
	// maxFLACQueued bounds the decoded samples waiting to be handed over, over 40 seconds of 48 kHz stereo:
	// a few bytes can stand for a whole frame of silence, so maxFLACBuffer alone does not bound them.
	maxFLACQueued = 1 << 22
	// maxFLACReread bounds the bytes read again for one frame that comes in pieces: each piece has the frame
	// read from its start, so a large one in very small pieces costs far more than its size.
	maxFLACReread     = 1 << 27
	maxFrameSyncTries = 256
	streamInfoLen     = 34
)

// flacDecoder wraps go-flac's FrameDecoder to decode FLAC frames delivered as discrete chunks
// (one frame per chunk in Sendspin) or split across arbitrary byte boundaries.
type flacDecoder struct {
	fd    *pcm.FrameDecoder
	buf   []byte
	tried int // offset past candidate sync positions already tried for the current frame
	tries int // number of failed candidate sync tries for the current frame
	// reread is how many bytes were read for the current frame without finding it whole.
	reread int
	queue  [][]int16
	// queued is how many samples queue holds.
	queued int
	err    error
}

func newFLACDecoder(header []byte) (decoder, error) {
	if len(header) == 0 {
		return nil, fmt.Errorf("sendspin: flac needs the codec header stream/start carries")
	}
	if len(header) > maxFLACBuffer {
		return nil, fmt.Errorf("sendspin: flac header exceeded %d bytes", maxFLACBuffer)
	}

	d := &flacDecoder{buf: append([]byte(nil), header...)}
	if err := d.parseHeader(); err != nil {
		return nil, err
	}
	return d, nil
}

// parseHeader consumes the "fLaC" marker and metadata blocks from d.buf, building the FrameDecoder
// once the last metadata block has arrived.
func (d *flacDecoder) parseHeader() error {
	if len(d.buf) < 4 {
		return nil
	}
	if string(d.buf[:4]) != "fLaC" {
		return fmt.Errorf("sendspin: flac header: missing fLaC marker")
	}

	pos := 4
	var streamInfo []byte
	for {
		if len(d.buf) < pos+4 {
			return nil
		}
		hdr := d.buf[pos : pos+4]
		last := hdr[0]&0x80 != 0
		blockType := hdr[0] & 0x7F
		blockLen := int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
		pos += 4

		if len(d.buf) < pos+blockLen {
			return nil
		}
		if streamInfo == nil {
			if blockType != 0 || blockLen != streamInfoLen {
				return fmt.Errorf("sendspin: flac header: expected STREAMINFO block")
			}
			streamInfo = d.buf[pos : pos+blockLen]
		}
		pos += blockLen
		if last {
			break
		}
	}

	fd, err := pcm.NewFrameDecoder(streamInfo)
	if err != nil {
		return fmt.Errorf("sendspin: flac header: %w", err)
	}
	if fd.StreamInfo().Channels <= 0 {
		return fmt.Errorf("sendspin: flac header says %d channels", fd.StreamInfo().Channels)
	}

	d.fd = fd
	d.consume(pos)
	if len(d.buf) == 0 {
		d.buf = nil
	}
	return nil
}

func (d *flacDecoder) consume(n int) {
	d.buf = d.buf[:copy(d.buf, d.buf[min(n, len(d.buf)):])]
	d.tried, d.tries, d.reread = 0, 0, 0
}

func (d *flacDecoder) fail(err error) error {
	d.err = err
	d.buf = nil
	d.tried, d.tries, d.reread = 0, 0, 0
	d.queue, d.queued = nil, 0
	d.fd = nil
	return err
}

// nextSync returns the offset >= from of the next 14-bit FLAC frame sync code (0x3FFE), or -1.
func nextSync(b []byte, from int) int {
	limit := len(b) - 1
	for from < limit {
		off := bytes.IndexByte(b[from:limit], 0xFF)
		if off < 0 {
			return -1
		}
		idx := from + off
		if (b[idx+1] & 0xFE) == 0xF8 {
			return idx
		}
		from = idx + 1
	}
	return -1
}

func (d *flacDecoder) unpack(pcmBytes []byte) []int16 {
	bits := d.fd.StreamInfo().BitDepth
	bytesPS := (bits + 7) / 8
	shift := bits - speaker.Bits
	count := len(pcmBytes) / bytesPS
	out := make([]int16, count)

	if bytesPS == 2 && shift == 0 {
		for i := range count {
			out[i] = int16(binary.LittleEndian.Uint16(pcmBytes[i*2:]))
		}
		return out
	}

	signShift := 32 - bytesPS*8
	for i := range count {
		off := i * bytesPS
		var s int32
		for b := range bytesPS {
			s |= int32(pcmBytes[off+b]) << (8 * b)
		}
		if signShift > 0 {
			s = (s << signShift) >> signShift
		}
		if shift > 0 {
			s >>= shift
		}
		out[i] = int16(s)
	}
	return out
}

// tryDecode attempts to decode d.buf[:end], consuming those bytes and queueing the frame on success.
// It returns (false, nil) only when the frame is incomplete (flac.ErrTruncatedStream); any other
// decode failure is returned as an error.
func (d *flacDecoder) tryDecode(end int) (bool, error) {
	pcmBytes, _, err := d.fd.DecodeInterleaved(d.buf[:end])
	if err == nil {
		frame := d.unpack(pcmBytes)
		d.queue = append(d.queue, frame)
		d.queued += len(frame)
		d.consume(end)
		return true, nil
	}
	d.reread += end
	if errors.Is(err, flac.ErrTruncatedStream) {
		return false, nil
	}
	return false, err
}

func isFatalFLACError(err error) bool {
	return errors.Is(err, flac.ErrStreamInfoMismatch) || errors.Is(err, flac.ErrSampleOutOfRange)
}

func (d *flacDecoder) feedAndParse(chunk []byte) error {
	if d.err != nil {
		return d.err
	}
	if len(chunk) > 0 {
		if len(d.buf)+len(chunk) > maxFLACBuffer {
			return d.fail(fmt.Errorf("sendspin: flac buffer exceeded %d bytes", maxFLACBuffer))
		}
		d.buf = append(d.buf, chunk...)
	}

	if d.fd == nil {
		if err := d.parseHeader(); err != nil {
			return d.fail(err)
		}
		if d.fd == nil {
			return nil
		}
	}

	for len(d.buf) >= 2 {
		if d.queued > maxFLACQueued {
			return d.fail(fmt.Errorf("sendspin: flac: more than %d decoded samples waiting", maxFLACQueued))
		}
		if d.reread > maxFLACReread {
			return d.fail(errors.New("sendspin: flac: a frame in too many pieces"))
		}
		sync := nextSync(d.buf, 0)
		if sync < 0 {
			// Keep a trailing 0xFF in case the next chunk starts with 0xF8/0xF9.
			if d.buf[len(d.buf)-1] == 0xFF {
				d.buf[0] = 0xFF
				d.buf = d.buf[:1]
			} else {
				d.buf = d.buf[:0]
			}
			d.tried = 0
			d.tries = 0
			return nil
		}
		if sync > 0 {
			d.consume(sync)
		}

		// Try only new candidate sync boundaries since the previous chunk so repeated FF F8 bytes
		// are never re-decoded on every arrival.
		decoded := false
		for pos := nextSync(d.buf, max(d.tried, 2)); pos > 0; pos = nextSync(d.buf, pos+1) {
			if d.tries >= maxFrameSyncTries {
				return d.fail(fmt.Errorf("sendspin: flac: too many candidate frame syncs"))
			}
			ok, err := d.tryDecode(pos)
			if ok {
				decoded = true
				break
			}
			if err != nil && isFatalFLACError(err) {
				return d.fail(fmt.Errorf("sendspin: flac: %w", err))
			}
			d.tried = pos + 1
			d.tries++
		}
		if decoded {
			continue
		}

		// Avoid dropping a trailing 0xFF that may start the next frame's split sync.
		if d.buf[len(d.buf)-1] == 0xFF {
			ok, err := d.tryDecode(len(d.buf) - 1)
			if ok {
				continue
			}
			if err != nil && isFatalFLACError(err) {
				return d.fail(fmt.Errorf("sendspin: flac: %w", err))
			}
		}

		ok, err := d.tryDecode(len(d.buf))
		if err != nil {
			return d.fail(fmt.Errorf("sendspin: flac: %w", err))
		}
		if !ok {
			return nil
		}
	}
	return nil
}

// decode hands back one frame, or nothing when this chunk did not finish one. Never more than one: they
// would all be placed at this chunk's timestamp, and where a frame belongs is the whole point.
func (d *flacDecoder) decode(chunk []byte) ([]int16, error) {
	if err := d.feedAndParse(chunk); err != nil {
		return nil, err
	}
	if len(d.queue) == 0 {
		return nil, nil
	}
	pcm := d.queue[0]
	d.queue[0] = nil
	d.queue = d.queue[1:]
	d.queued -= len(pcm)
	if len(d.queue) == 0 {
		d.queue = d.queue[:0]
	}
	return pcm, nil
}

// decodeAll hands back every frame the chunk finished, one after the other: for a protocol whose chunk
// is a span of the stream starting at its timestamp, frames and all (Snapcast), rather than one frame.
func (d *flacDecoder) decodeAll(chunk []byte) ([]int16, error) {
	if err := d.feedAndParse(chunk); err != nil {
		return nil, err
	}
	switch len(d.queue) {
	case 0:
		return nil, nil
	case 1:
		pcm := d.queue[0]
		d.queue[0] = nil
		d.queue, d.queued = d.queue[:0], 0
		return pcm, nil
	}
	var pcm []int16
	for _, f := range d.queue {
		pcm = append(pcm, f...)
	}
	clear(d.queue)
	d.queue, d.queued = d.queue[:0], 0
	return pcm, nil
}

func (d *flacDecoder) close() error {
	if d.err == nil {
		d.fail(io.EOF)
	}
	return nil
}
