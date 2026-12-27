// Package spinel stands between an OpenThread host (Home Assistant's border router) and a radio program that
// lacks two abilities the host asks for: securing a frame it is given to send ("tx-security") and sending at a
// set time ("tx-timing"). The first it does itself. The second it only claims: see "Send time" below.
//
// The stream is Spinel in HDLC-lite frames, both ways. All of it passes byte for byte as it came, frames that
// are broken and streams that are not Spinel included, but for this:
//
//   - The answer to RADIO_CAPS has the two abilities added, where the radio lacks them. A host that never asks
//     has nothing else changed for it, but for the first message below.
//   - A frame the host leaves for the radio to secure gets its key index, frame counter, encryption and MIC
//     (transmit.go), and goes on marked as done, which the radio's program then takes as it is.
//   - The result of sending such a frame has the key index and counter in it, should the radio leave them out.
//   - The radio's "I have started" at the start of a session is kept from the host (boot).
//
// # Send time
//
// A send time is for children that listen at set moments only (CSL, Thread 1.2's "synchronized sleepy" ones).
// The window is a few milliseconds and the time is the radio's own clock. With the host on the far side of Wi-Fi
// and a radio program that takes no time, a frame can't be put there, so the time is taken out and the frame
// goes at once. The child misses it, the host counts it out of step after four tries (OpenThread,
// csl_tx_scheduler.cpp) and holds what it has for the child's next poll. Nothing else in OpenThread's host
// uses a send time as Home Assistant builds it: time sync is off there. The host refuses to start without the
// claim.
//
// # Keys
//
// The network's keys pass through here. They are kept for the session alone, are never logged, and are wiped
// at its end as far as Go allows: the standard library's AES keeps its own expanded copy until the memory is
// used again.
package spinel

import (
	"io"
	"sync"
	"time"
)

const (
	cmdReset = 1
	cmdSet   = 3
	cmdIs    = 6

	propLastStatus   = 0x00
	propLongAddr     = 0x34
	propStreamRaw    = 0x71
	propMACKey       = 0x800
	propFrameCounter = 0x801
	propRadioCaps    = 0x120b

	capTxSecurity = 1 << 5
	capTxTiming   = 1 << 6

	statusResetFirst = 112
	statusResetLast  = 127 // OpenThread's 128 is the end, not one of them
	// statusAbort is OpenThread's own error 11, "aborted", as its radio program says it: the one error for a
	// frame that never went out that its host takes in its stride (sub_mac.cpp, HandleTransmitDone).
	statusAbort = 16384 + 11

	flagAckedSecure = 0x20 // the radio acknowledged a frame with a secured one, for which it used up a counter
)

// Stats is what a session came to, for the log: numbers alone.
type Stats struct {
	Secured int // frames secured here
	Renewed int // of those, ones the host had numbered itself that got a new number
	Refused int // frames that could not be secured, and were not sent
	Timed   int // frames whose send time was taken out
}

// A Bridge is one session: one host, one run of the radio's program. FromHost and FromRadio may each be written
// to by a goroutine of its own.
type Bridge struct {
	toHost, toRadio io.Writer

	up, down lane

	hostMu  sync.Mutex // held to write to the host
	pendMu  sync.Mutex
	pending []byte // whole frames of our own for the host, to go between two of the radio's

	mu    sync.Mutex // everything below; never held while writing
	tx    transmitter
	stats Stats
	caps  uint32 // the abilities added to the radio's
	first bool   // the radio has said something
	asked bool   // the host has sent the radio a reset, and it has not been answered
	boot  []byte // the radio's first message, kept back until bootTimer
	timer *time.Timer
	done  bool
}

// bootWait is how long the radio's first message is kept back when it may be the answer to the host's reset.
// The host's reset is waiting for the radio by then, so an answer of its own is quick to follow. Not longer:
// OpenThread's host gives up on a reset after two seconds, and the radio's program has taken some of them to
// start. A variable, for tests.
var bootWait = 300 * time.Millisecond

// New is a session between the two. used outlives it: see Counters.
func New(used *Counters, toHost, toRadio io.Writer) *Bridge {
	return &Bridge{toHost: toHost, toRadio: toRadio, tx: transmitter{used: used}}
}

// FromHost takes what the host sends.
func (b *Bridge) FromHost() io.Writer { return hostSide{b} }

// FromRadio takes what the radio sends.
func (b *Bridge) FromRadio() io.Writer { return radioSide{b} }

// Close wipes the keys, once nothing is written any more.
func (b *Bridge) Close() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done = true
	if b.timer != nil {
		b.timer.Stop()
	}
	b.tx.reset()
	b.up.wipe()
	b.down.wipe()
	return b.stats
}

type hostSide struct{ b *Bridge }

func (s hostSide) Write(p []byte) (int, error) {
	out := s.b.up.feed(p, fromHost, s.b.host)
	defer clear(out)
	if len(out) > 0 {
		if _, err := s.b.toRadio.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

type radioSide struct{ b *Bridge }

func (s radioSide) Write(p []byte) (int, error) {
	b := s.b
	b.hostMu.Lock()
	out := b.down.feed(p, fromRadio, b.radio)
	defer clear(out)
	var err error
	if len(out) > 0 {
		_, err = b.toHost.Write(out)
	}
	b.hostMu.Unlock()
	if err != nil {
		return 0, err
	}
	b.flush()
	return len(p), nil
}

// say sends the host a frame of our own, as soon as it does not land inside one of the radio's. It never waits
// for the host: whoever is writing to it takes the frame along.
func (b *Bridge) say(raw []byte) {
	b.pendMu.Lock()
	b.pending = append(b.pending, raw...)
	b.pendMu.Unlock()
	b.flush()
}

func (b *Bridge) flush() {
	for b.waiting() && b.hostMu.TryLock() {
		between := !b.down.inside()
		if between {
			b.pendMu.Lock()
			raw := b.pending
			b.pending = nil
			b.pendMu.Unlock()
			_, _ = b.toHost.Write(raw) // a host that has gone is noticed by the session
		}
		b.hostMu.Unlock()
		if !between {
			return // the radio's next write comes by here again
		}
	}
}

func (b *Bridge) waiting() bool {
	b.pendMu.Lock()
	defer b.pendMu.Unlock()
	return len(b.pending) > 0
}

// message is a Spinel frame taken apart as far as its property.
type message struct {
	tid  byte
	cmd  uint32
	prop uint32
	at   int // where the value starts
}

// parse answers false for anything that is not a command with a property, on the first interface.
func parse(f []byte) (m message, ok bool) {
	if len(f) < 2 || f[0]&0xf0 != 0x80 {
		return m, false
	}
	m.tid = f[0] & 0x0f
	cmd, n := uint7(f[1:])
	if n == 0 {
		return m, false
	}
	m.cmd, m.at = cmd, 1+n
	if cmd == cmdReset {
		return m, true
	}
	if m.prop, n = uint7(f[m.at:]); n == 0 {
		return m, false
	}
	m.at += n
	return m, true
}

// fromHost and fromRadio are which frames have to be seen whole before any of them goes on. begun is the start
// of a frame; the answer is not known yet while it is too short to tell.
func fromHost(begun []byte) (hold, known bool) {
	return holds(begun, cmdSet, propStreamRaw, propStreamRaw)
}

func fromRadio(begun []byte) (hold, known bool) {
	return holds(begun, cmdIs, propRadioCaps, propLastStatus)
}

func holds(f []byte, cmd, one, other uint32) (hold, known bool) {
	if len(f) > 0 && f[0]&0xf0 != 0x80 || len(f) > 1 && uint32(f[1]) != cmd {
		return false, true
	}
	if len(f) < 3 {
		return false, false
	}
	prop, n := uint7(f[2:])
	if n == 0 {
		return false, len(f) >= 2+5
	}
	return prop == one || prop == other, true
}

// verdict is what becomes of a frame: as it came, another in its place, or nothing at all.
type verdict struct {
	replace []byte
	drop    bool
}

// host sees each good frame from the host. Only a held one can be replaced.
func (b *Bridge) host(f []byte) (v verdict) {
	m, ok := parse(f)
	if !ok {
		return v
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	value := f[m.at:]
	switch {
	case m.cmd == cmdReset:
		b.tx.reset()
		b.asked = true
	case m.cmd != cmdSet:
	case m.prop == propLongAddr:
		b.tx.setAddress(value)
	case m.prop == propMACKey:
		b.tx.setKeys(value)
	case m.prop == propFrameCounter:
		b.tx.setCounter(value)
	case m.prop == propStreamRaw:
		return b.send(f, m)
	}
	return v
}

// send is a frame for the air.
func (b *Bridge) send(f []byte, m message) (v verdict) {
	var changed bool
	out := append([]byte(nil), f...)
	value := out[m.at:]
	if b.caps&capTxTiming != 0 && dropTime(value) {
		b.stats.Timed++
		changed = true
	}
	if b.caps&capTxSecurity != 0 {
		switch b.tx.secure(m.tid, value) {
		case secured:
			b.stats.Secured++
			changed = true
		case renewed:
			b.stats.Secured++
			b.stats.Renewed++
			changed = true
		case refused:
			// Sent as it is, it would be on the air in the clear.
			b.stats.Refused++
			if m.tid != 0 {
				answer := append([]byte{f[0], cmdIs, propLastStatus}, putUint7(statusAbort)...)
				go b.say(encode(append(answer, 0, 0))) // b.mu is held here, and say may write
			}
			return verdict{drop: true}
		}
	}
	if changed {
		v.replace = out
	}
	return v
}

// radio sees each good frame from the radio. Only a held one can be replaced.
func (b *Bridge) radio(f []byte) (v verdict) {
	m, ok := parse(f)
	first := !b.seen()
	if !ok || m.cmd != cmdIs {
		return v
	}
	value := f[m.at:]
	b.mu.Lock()
	defer b.mu.Unlock()
	switch m.prop {
	case propStreamRaw:
		b.tx.received(value)
	case propRadioCaps:
		have, n := uint7(value)
		add := uint32(capTxSecurity|capTxTiming) &^ have
		if n == 0 || add == 0 {
			return v
		}
		b.caps = add
		out := append(append([]byte(nil), f[:m.at]...), putUint7(have|add)...)
		v.replace = append(out, value[n:]...)
	case propLastStatus:
		status, n := uint7(value)
		if n == 0 {
			return v
		}
		if m.tid != 0 {
			if out := b.tx.result(m.tid, value); out != nil {
				v.replace = append(append([]byte(nil), f[:m.at]...), out...)
			}
			return v
		}
		if status < statusResetFirst || status > statusResetLast {
			return v
		}
		return b.restarted(f, first)
	}
	return v
}

func (b *Bridge) seen() (was bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	was, b.first = b.first, true
	return was
}

// restarted is the radio saying it has started. It has forgotten the keys, and so does this.
//
// The first time in a session it is the program's own start. The host resets the radio before all else, so it
// may hear of two starts, and Ziggurat takes the second for a radio that has crashed and begins again five
// seconds later (Zigbee2MQTT and Home Assistant's border router do not mind). So the first is kept from it. If
// the host has asked for a reset already and no second start comes, that was the answer, the radio having had
// one start for both: then it is passed on a little late.
func (b *Bridge) restarted(f []byte, first bool) (v verdict) {
	b.tx.reset()
	if !first {
		b.asked, b.boot = false, nil
		if b.timer != nil {
			b.timer.Stop()
		}
		return v
	}
	if b.asked {
		b.boot = encode(f)
		b.timer = time.AfterFunc(bootWait, func() {
			b.mu.Lock()
			raw := b.boot
			b.boot = nil
			if b.done {
				raw = nil
			}
			b.mu.Unlock()
			if raw != nil {
				b.say(raw)
			}
		})
	}
	return verdict{drop: true}
}
