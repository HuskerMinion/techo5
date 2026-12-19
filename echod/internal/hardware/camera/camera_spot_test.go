//go:build spot

package camera

import (
	"testing"
	"time"
)

// rggb makes a frame whose red, green and blue sites carry the given levels.
func rggb(r, g, b byte) []byte {
	raw := make([]byte, frameBytes)
	for y := 0; y < sensorH; y++ {
		for x := 0; x < sensorW; x++ {
			v := g
			switch {
			case y%2 == 0 && x%2 == 0:
				v = r
			case y%2 == 1 && x%2 == 1:
				v = b
			}
			raw[y*sensorW+x] = v
		}
	}
	return raw
}

// A tinted flat field comes out gray: the white balance evens the channels, and the demosaic fills
// every pixel, edges included.
func TestConvertBalancesAFlatField(t *testing.T) {
	img, tone := convert(rggb(40, 80, 60))
	if tone.gainR < 1.9 || tone.gainR > 2.1 || tone.gainB < 1.2 || tone.gainB > 1.45 {
		t.Fatalf("gains R %.2f B %.2f, want about 2 and 1.33", tone.gainR, tone.gainB)
	}
	for _, p := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {320, 240}, {639, 479}, {638, 479}} {
		j := (p[1]*sensorW + p[0]) * 4
		r, g, b := int(img.Pix[j]), int(img.Pix[j+1]), int(img.Pix[j+2])
		if abs(r-g) > 6 || abs(b-g) > 6 {
			t.Errorf("pixel %v is %d,%d,%d, not gray", p, r, g, b)
		}
	}
}

// Levels are stretched: the brightest cells reach white, and a dark frame is not stretched into noise.
func TestLevels(t *testing.T) {
	raw := rggb(10, 10, 10)
	for i := 0; i < sensorW*40; i++ {
		raw[i] = 200
	}
	tn := stats(raw)
	if tn.white < 150 {
		t.Errorf("white point %d, want the bright rows near it", tn.white)
	}
	if dark := stats(rggb(2, 2, 2)); dark.white-dark.black < 24 {
		t.Errorf("a black frame spans %d..%d, want at least 24 levels", dark.black, dark.white)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// The ISP takes a slot's address 0.7 to 1 ms after the frame counter ticks, and the loop's aim lands on
// either side of that. Played against a model of the ISP, with aims late at random, ticks the loop
// does not see at all and passes that write nothing (as the first after a start can be), the frames
// handed out only ever go forward, none twice, and each is the one that just ended unless the loop
// missed a tick; none is lost but where the loop missed the tick or nothing was written.
func TestStreamHandsOutTheFrameThatLanded(t *testing.T) {
	d := &device{buf: make([]byte, slots*frameBytes)}
	rnd := uint32(1)
	chance := func(pct uint32) bool { // a small LCG, for the same run every time
		rnd = rnd*1664525 + 1013904223
		return rnd>>16%100 < pct
	}
	fill := func(slot, frame int) { // the DMA writes a frame, its number in the first bytes
		b := d.slot(slot)
		b[0], b[1] = byte(frame), byte(frame>>8)
		for j := frameBytes - markLen; j < frameBytes; j++ {
			b[j] = byte(frame + j)
		}
	}
	reg := 0 // the address in IMGO's register, as slot
	r := ring{aimed: 0, before: -1}
	d.mark(r.aimed)
	latched := reg // the slot the running frame goes into
	handed, missed, justMissed, shown := 0, 0, false, 0
	for k := 1; k <= 5000; k++ {
		empty := chance(3)
		if !empty {
			fill(latched, k) // frame k ends, the counter ticks
		}
		if chance(5) {
			missed, justMissed = missed+1, true
			latched = reg // the loop did not see the tick; the next frame starts with the old aim
			continue
		}
		afterMiss := justMissed
		justMissed = false
		late := chance(50)
		got := -1
		d.tick(&r, func(slot int) {
			if late {
				latched = reg // the aim was late: the next frame goes where the last one was aimed
			} else {
				latched = slot
			}
			reg = slot
		}, func(b []byte) { got = int(b[0]) | int(b[1])<<8 })
		if got < 0 {
			if k > 1 && !afterMiss && !empty {
				t.Fatalf("frame %d: nothing handed out", k)
			}
			continue
		}
		if got <= shown || got != k && !afterMiss {
			t.Fatalf("frame %d ended, frame %d handed out (frame %d shown before)", k, got, shown)
		}
		shown = got
		handed++
	}
	if handed < 5000*85/100 {
		t.Errorf("handed out %d of 5000 frames, %d ticks missed", handed, missed)
	}
}

// The next aim is never the slot just aimed at nor the one being handed out.
func TestNextSlotAvoidsBusySlots(t *testing.T) {
	for aimed := range slots {
		for done := -1; done < slots; done++ {
			for before := -1; before < slots; before++ {
				n := nextSlot(aimed, done, before)
				busy := done
				if busy < 0 {
					busy = before
				}
				if n < 0 || n >= slots || n == aimed || n == busy {
					t.Errorf("nextSlot(%d, %d, %d) = %d", aimed, done, before, n)
				}
			}
		}
	}
}

// Frames 61 ms apart are the 13 MHz clock rook's kernel leaves the sensor on; 33 ms apart are not,
// even with a long frame after the start or a tick the loop did not see in among them.
func TestClockCheck(t *testing.T) {
	ms := time.Millisecond
	for _, c := range []struct {
		name   string
		gaps   []time.Duration // between ticks; 0 stands for a tick not seen, two counts in one gap
		slow   bool
		period time.Duration
	}{
		{"13 MHz", []time.Duration{61 * ms, 61 * ms, 62 * ms}, true, 61 * ms},
		{"13 MHz, a long first frame", []time.Duration{83 * ms, 61 * ms, 61 * ms}, true, 61 * ms},
		{"24 MHz", []time.Duration{34 * ms, 33 * ms, 34 * ms}, false, 33 * ms},
		{"24 MHz, a long first frame", []time.Duration{90 * ms, 34 * ms, 34 * ms}, false, 34 * ms},
		{"24 MHz, a tick not seen", []time.Duration{34 * ms, 0, 34 * ms, 34 * ms}, false, 34 * ms},
		{"24 MHz, the first ticks not seen", []time.Duration{0, 0, 0, 34 * ms, 33 * ms, 34 * ms}, false, 33 * ms},
	} {
		var cc clockCheck
		at, cnt := time.Unix(1000, 0), uint32(254) // the count wraps on the way
		cc.tick(at, cnt)
		var decided, slow bool
		var period time.Duration
		for _, g := range c.gaps {
			if decided {
				break
			}
			if g == 0 {
				at, cnt = at.Add(68*ms), cnt+2
			} else {
				at, cnt = at.Add(g), cnt+1
			}
			decided, slow, period = cc.tick(at, cnt&0xFF)
		}
		if !decided || slow != c.slow || period != c.period {
			t.Errorf("%s: decided %v slow %v period %v, want slow %v period %v", c.name, decided, slow, period, c.slow, c.period)
		}
		if again, _, _ := cc.tick(at.Add(61*ms), (cnt+1)&0xFF); again {
			t.Errorf("%s: decided twice", c.name)
		}
	}
}
