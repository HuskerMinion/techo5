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
//   - The host's question for the radio's time is answered here (radioNow).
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
	"encoding/binary"
	"io"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	cmdReset = 1
	cmdGet   = 2
	cmdSet   = 3
	cmdIs    = 6

	propLastStatus   = 0x00
	propLongAddr     = 0x34
	propStreamRaw    = 0x71
	propMACKey       = 0x800
	propFrameCounter = 0x801
	propTimestamp    = 0x802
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

	// The locks are taken in this order, any of them left out: hostMu, mu, pendMu. Only hostMu is ever held
	// while writing.
	hostMu sync.Mutex // held to write to the host, and for down
	mu     sync.Mutex // everything from tx on
	pendMu sync.Mutex // pending

	up      lane   // the host's writer has it alone
	answers []byte // so has it this: what the host is to be told once its write is through
	down    lane

	pending []byte // whole frames of our own for the host, to go between two of the radio's
	closed  bool   // set with all three locks held, so that any one is enough to read it

	tx    transmitter
	stats Stats
	caps  uint32 // the abilities added to the radio's
	first bool   // the radio has said something
	asked bool   // the host has sent the radio a reset, and it has not been answered
	boot  []byte // the radio's first message, kept back until bootTimer
	timer *time.Timer
}

// pendingMost is how much may wait for the host. It has at most fifteen frames on their way at a time, with an
// answer of a dozen bytes for each: more is a host that does not read, and what is past it is left out.
const pendingMost = 1 << 10

// bootWait is how long the radio's first message is kept back when it may be the answer to the host's reset.
// The host's reset is waiting for the radio by then, so an answer of its own is quick to follow. Not longer:
// OpenThread's host gives up on a reset after two seconds, and the radio's program has taken some of them to
// start. A variable, for tests.
var bootWait = 300 * time.Millisecond

// radioNow is the radio's clock, in microseconds, for a host that asks (RCP_TIMESTAMP). Amazon's radio program
// ends itself when it is asked, and OpenThread's host asks as soon as its interface is up and every minute after,
// so the question must never get there. The times the radio puts on the frames it receives are the kernel's time
// since the start, cut to 32 bits, as far as they show (Echo 4th gen, 2026-12-27), so this is the same. The host
// works out send times from the two; those are taken out (see "Send time"), so nothing hangs on it being exact.
// A variable, for tests.
var radioNow = func() uint64 {
	var t unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &t) // it never fails
	return uint64(t.Nano()/1000) & 0xffffffff
}

// New is a session between the two. used outlives it: see Counters.
func New(used *Counters, toHost, toRadio io.Writer) *Bridge {
	return &Bridge{toHost: toHost, toRadio: toRadio, tx: transmitter{used: used}}
}

// FromHost takes what the host sends.
func (b *Bridge) FromHost() io.Writer { return hostSide{b} }

// FromRadio takes what the radio sends.
func (b *Bridge) FromRadio() io.Writer { return radioSide{b} }

// Close ends the session: nothing is written to either side any more, and the keys are wiped. It is for when both
// writers are done with; what is still to be said to the host by then is not.
func (b *Bridge) Close() Stats {
	b.hostMu.Lock()
	defer b.hostMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pendMu.Lock()
	defer b.pendMu.Unlock()
	b.closed, b.pending, b.boot = true, nil, nil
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
	b := s.b
	if b.over() {
		return 0, io.ErrClosedPipe
	}
	out := b.up.feed(p, fromHost, b.host)
	defer clear(out)
	if len(out) > 0 {
		if _, err := b.toRadio.Write(out); err != nil {
			return 0, err
		}
	}
	if len(b.answers) > 0 {
		b.say(b.answers)
		b.answers = b.answers[:0]
	}
	return len(p), nil
}

type radioSide struct{ b *Bridge }

func (s radioSide) Write(p []byte) (int, error) {
	if err := s.write(p); err != nil {
		return 0, err
	}
	s.b.flush()
	return len(p), nil
}

func (s radioSide) write(p []byte) (err error) {
	b := s.b
	b.hostMu.Lock()
	defer b.hostMu.Unlock()
	if b.closed {
		return io.ErrClosedPipe
	}
	out := b.down.feed(p, fromRadio, b.radio)
	defer clear(out)
	if len(out) > 0 {
		_, err = b.toHost.Write(out)
	}
	return err
}

func (b *Bridge) over() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// say sends the host frames of our own, as soon as they do not land inside one of the radio's. While somebody
// else is writing to the host it does not wait: they take it along.
func (b *Bridge) say(raw []byte) {
	b.add(raw)
	b.flush()
}

func (b *Bridge) add(raw []byte) {
	b.pendMu.Lock()
	defer b.pendMu.Unlock()
	if !b.closed && len(b.pending)+len(raw) <= pendingMost {
		b.pending = append(b.pending, raw...)
	}
}

// flush writes what is pending. Whoever finds hostMu taken leaves it to the one that has it, who looks again
// after letting it go.
func (b *Bridge) flush() {
	for b.waiting() && b.hostMu.TryLock() {
		if b.closed || b.down.inside() {
			b.hostMu.Unlock()
			return // for good, or until the radio's next write comes by here again
		}
		b.pendMu.Lock()
		raw := b.pending
		b.pending = nil
		b.pendMu.Unlock()
		if len(raw) > 0 {
			_, _ = b.toHost.Write(raw) // a host that has gone is noticed by the session
		}
		b.hostMu.Unlock()
	}
}

func (b *Bridge) waiting() bool {
	b.pendMu.Lock()
	defer b.pendMu.Unlock()
	return len(b.pending) > 0
}

// message is a Spinel frame taken apart as far as its property.
type message struct {
	header byte // as an answer to it has it
	tid    byte
	other  bool // it is for another interface than the first
	cmd    uint32
	prop   uint32
	at     int // where the value starts
}

const (
	headerSpinel = 0x80 // the one bit OpenThread's radio program looks at to know a Spinel frame
	headerOther  = 0x30 // the interface
)

// parse answers false for anything that is not a command with a property. It reads a frame as OpenThread's
// radio program does (ncp_base.cpp, HandleReceive and HandleCommand), however oddly it is written: what that
// takes for a frame to send must be one here. holds has to agree with it.
func parse(f []byte) (m message, ok bool) {
	if len(f) < 2 || f[0]&headerSpinel == 0 {
		return m, false
	}
	m.header, m.tid, m.other = headerSpinel|f[0]&0x3f, f[0]&0x0f, f[0]&headerOther != 0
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
	if hold, known = holds(begun, cmdSet, propStreamRaw, propStreamRaw); hold || !known {
		return hold, known
	}
	return holds(begun, cmdGet, propTimestamp, propTimestamp)
}

func fromRadio(begun []byte) (hold, known bool) {
	return holds(begun, cmdIs, propRadioCaps, propLastStatus)
}

func holds(f []byte, cmd, one, other uint32) (hold, known bool) {
	if len(f) == 0 {
		return false, false
	}
	if f[0]&headerSpinel == 0 {
		return false, true
	}
	f = f[1:]
	is, n := uint7(f)
	if n == 0 {
		return false, len(f) >= uint7Most // not a number, or not all there yet
	}
	if is != cmd {
		return false, true
	}
	f = f[n:]
	prop, n := uint7(f)
	if n == 0 {
		return false, len(f) >= uint7Most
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
	case m.cmd == cmdSet && m.prop == propStreamRaw:
		return b.send(f, m)
	case m.cmd == cmdGet && m.prop == propTimestamp:
		answer := append([]byte{m.header, cmdIs}, putUint7(propTimestamp)...)
		b.answers = append(b.answers, encode(binary.LittleEndian.AppendUint64(answer, radioNow()))...)
		return verdict{drop: true}
	case m.cmd == cmdReset: // the radio starts again as a whole, whichever interface it was said to
		b.tx.reset()
		b.asked = true
	case m.other: // with keys and counters of its own, and no abilities claimed
	case m.cmd != cmdSet:
	case m.prop == propLongAddr:
		b.tx.setAddress(value)
	case m.prop == propMACKey:
		b.tx.setKeys(value)
	case m.prop == propFrameCounter:
		b.tx.setCounter(value)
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
		done := refused
		if !m.other {
			done = b.tx.secure(m.tid, value)
		} else if !unsecured(value) {
			done = untouched
		}
		switch done {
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
				answer := append([]byte{m.header, cmdIs, propLastStatus}, putUint7(statusAbort)...)
				b.answers = append(b.answers, encode(append(answer, 0, 0))...)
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
	if !ok || m.other || m.cmd != cmdIs {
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
			// Nothing of the radio's can come between looking and queuing: a second start that is here by
			// now has taken this one away, and one still to come goes after it.
			b.hostMu.Lock()
			b.mu.Lock()
			raw := b.boot
			b.boot = nil
			b.mu.Unlock()
			b.add(raw)
			b.hostMu.Unlock()
			b.flush()
		})
	}
	return verdict{drop: true}
}
