// Package rtph264 turns an H.264 access unit into the RTP packets that carry it (RFC 6184, packetization
// mode 1): a NAL unit that fits a packet goes whole, one that does not goes in fragmentation units
// (FU-A). For the camera served over RTSP once there is an encoder (lib/h264enc), which recorders that
// take only H.264 from an ONVIF camera, UniFi Protect among them, need.
//
// The access units come as an encoder writes them, Annex B: each NAL unit after a start code. The
// sequence and picture parameter sets go with every keyframe, in band, and in the SDP as
// sprop-parameter-sets (FMTP) when they are known before the stream starts.
package rtph264

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
)

// PayloadType is the dynamic RTP payload type the stream uses, and ClockRate H.264's clock.
const (
	PayloadType = 96
	ClockRate   = 90000
)

// NAL unit types this package looks at.
const (
	typeIDR = 5
	typeSPS = 7
	typePPS = 8
	typeFUA = 28
)

// Frame is one access unit, taken apart into its NAL units.
type Frame struct {
	NALs [][]byte // without start codes
	Key  bool     // an IDR picture, which a viewer can start from
}

var errEmpty = errors.New("rtph264: no NAL units in the access unit")

// Parse takes an Annex B access unit apart.
func Parse(au []byte) (Frame, error) {
	var f Frame
	for _, n := range Split(au) {
		f.NALs = append(f.NALs, n)
		if n[0]&0x1f == typeIDR {
			f.Key = true
		}
	}
	if len(f.NALs) == 0 {
		return Frame{}, errEmpty
	}
	return f, nil
}

// Split is the NAL units of an Annex B stream, without their start codes (three bytes or four) and with
// the zero bytes that trail one dropped. Empty units are left out.
func Split(b []byte) [][]byte {
	var out [][]byte
	start := -1
	for i := 0; i+2 < len(b); {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			if start >= 0 {
				if n := bytes.TrimRight(b[start:i], "\x00"); len(n) > 0 {
					out = append(out, n)
				}
			}
			i += 3
			start = i
			continue
		}
		i++
	}
	if start >= 0 && start < len(b) {
		if n := bytes.TrimRight(b[start:], "\x00"); len(n) > 0 {
			out = append(out, n)
		}
	}
	return out
}

// ParamSets is the frame's sequence and picture parameter sets, nil where it has none.
func (f Frame) ParamSets() (sps, pps []byte) {
	for _, n := range f.NALs {
		switch n[0] & 0x1f {
		case typeSPS:
			if sps == nil {
				sps = n
			}
		case typePPS:
			if pps == nil {
				pps = n
			}
		}
	}
	return sps, pps
}

// FMTP is the SDP's a=fmtp parameters for a stream with these parameter sets; with none known, only the
// packetization mode, and the viewer takes them from the stream.
func FMTP(sps, pps []byte) string {
	s := "packetization-mode=1"
	if len(sps) >= 4 {
		s += ";profile-level-id=" + hex.EncodeToString(sps[1:4])
		if len(pps) > 0 {
			s += ";sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(sps) + "," + base64.StdEncoding.EncodeToString(pps)
		}
	}
	return s
}

// Packets is the frame as RTP packets of at most mtu bytes, the header included, numbered on from *seq,
// with the marker on the last. Every packet is its own slice.
func (f Frame) Packets(seq *uint16, ts, ssrc uint32, mtu int) [][]byte {
	const hdr = 12
	room := mtu - hdr
	var out [][]byte
	packet := func(payloadLen int) []byte {
		p := make([]byte, hdr, hdr+payloadLen)
		p[0] = 0x80
		p[1] = PayloadType
		binary.BigEndian.PutUint16(p[2:], *seq)
		binary.BigEndian.PutUint32(p[4:], ts)
		binary.BigEndian.PutUint32(p[8:], ssrc)
		*seq++
		return p
	}
	for _, n := range f.NALs {
		if len(n) <= room {
			out = append(out, append(packet(len(n)), n...))
			continue
		}
		// FU-A: the NAL header's F and NRI bits in the indicator, its type in the FU header, and its
		// payload after the header byte in pieces.
		ind := n[0]&0xe0 | typeFUA
		typ := n[0] & 0x1f
		rest := n[1:]
		first := true
		for len(rest) > 0 {
			k := min(len(rest), room-2)
			fu := typ
			if first {
				fu |= 0x80
			}
			if k == len(rest) {
				fu |= 0x40
			}
			p := append(packet(k+2), ind, fu)
			out = append(out, append(p, rest[:k]...))
			rest = rest[k:]
			first = false
		}
	}
	if len(out) > 0 {
		out[len(out)-1][1] |= 0x80
	}
	return out
}
