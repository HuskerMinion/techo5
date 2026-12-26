package linein

import "github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"

const (
	// startLevel is the level that starts it, about -42 dBFS as for a phone (media's audibleFloor), and
	// stayLevel, -48 dBFS, what keeps it going through a quiet passage.
	startLevel = 256
	stayLevel  = 128

	// startPieces of startLevel with no break of breakPieces is something playing (300 ms), rather than the
	// click of a plug. quietPieces under stayLevel is it over (15 s): longer than the gap between songs.
	startPieces = 15
	breakPieces = 25
	quietPieces = 750

	// highPass is the filter's pole for 150 Hz at 48 kHz.
	highPass = 0.98075

	// mains50 and mains60 are the mains' periods at 48 kHz, 50 and 60 Hz.
	mains50 = speaker.Rate / 50
	mains60 = speaker.Rate / 60
)

// hears tells something playing from an idle cable. It listens above 150 Hz, so that an offset of the
// converter's is not heard at all, and to what changes from one period of the mains to the next: the hum of
// a cable open at its far end is the same in each, harmonics and all, and does not count however loud it is.
// So is a steady tone at a multiple of 50 or 60 Hz, which music is not.
type hears struct {
	on         bool
	run, quiet int
	last       float32 // the last read's peak
	x, y       [2]float32
	past       [mains50][2]float32 // the last 20 ms over the filter, round from at
	at         int
}

// take is one read, and says whether something started or stopped playing with it.
func (h *hears) take(b []byte) (changed bool) {
	peak := h.peak(b)
	least := float32(startLevel)
	if h.on {
		least = stayLevel
	}
	if peak >= least {
		h.run++
		h.quiet = 0
	} else {
		h.quiet++
	}
	switch {
	case h.on && h.quiet >= quietPieces:
		h.on = false
	case !h.on && h.quiet >= breakPieces:
		h.run = 0
		return false
	case !h.on && h.run >= startPieces:
		h.on = true
	default:
		return false
	}
	h.run, h.quiet = 0, 0
	return true
}

// peak is the loudest sample of b, stereo S16_LE, over the filter and with the mains' hum out: the lesser
// of what is left after the period before is taken off, at 50 Hz and at 60.
func (h *hears) peak(b []byte) float32 {
	var at50, at60 float32
	for i := 0; i+1 < len(b); i += 2 {
		c := i / 2 % 2
		x := float32(int16(uint16(b[i]) | uint16(b[i+1])<<8))
		h.y[c] = highPass * (h.y[c] + x - h.x[c])
		h.x[c] = x
		d50 := h.y[c] - h.past[h.at][c]
		d60 := h.y[c] - h.past[(h.at+mains50-mains60)%mains50][c]
		at50, at60 = max(at50, d50, -d50), max(at60, d60, -d60)
		h.past[h.at][c] = h.y[c]
		if c == 1 {
			h.at = (h.at + 1) % mains50
		}
	}
	h.last = min(at50, at60)
	return h.last
}
