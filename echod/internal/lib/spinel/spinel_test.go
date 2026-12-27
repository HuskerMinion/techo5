package spinel

import (
	"bytes"
	"crypto/aes"
	"encoding/binary"
	"math/rand"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

// session is a Bridge with a radio that has the GP712's abilities, asked for them already.
type session struct {
	*Bridge
	t        testing.TB
	hostGot  *lockedBuffer
	radioGot *fakeRadio
}

// fakeRadio takes what is written to the radio, and ends itself where Amazon's program does: when it is asked for
// its time, however that is written and whichever interface it is for. Nothing can be written to it after that.
type fakeRadio struct {
	lockedBuffer
	in   lane
	dead bool
}

func (r *fakeRadio) Write(p []byte) (int, error) {
	r.in.feed(p, func([]byte) (bool, bool) { return false, true }, func(f []byte) verdict {
		m, ok := parse(f)
		r.dead = r.dead || ok && m.cmd == cmdGet && m.prop == propTimestamp
		return verdict{}
	})
	if r.dead {
		return 0, syscall.EPIPE
	}
	return r.lockedBuffer.Write(p)
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuffer) Reset() { l.mu.Lock(); defer l.mu.Unlock(); l.b.Reset() }
func (l *lockedBuffer) take() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := bytes.Clone(l.b.Bytes())
	l.b.Reset()
	return b
}

func quiet(t testing.TB, used *Counters) *session {
	s := &session{t: t, hostGot: &lockedBuffer{}, radioGot: &fakeRadio{}}
	s.Bridge = New(used, s.hostGot, s.radioGot)
	return s
}

func newSession(t testing.TB, used *Counters) *session {
	s := quiet(t, used)
	s.fromRadio([]byte{0x81, 6, 0x8b, 0x24, 0x1f})
	s.hostGot.Reset()
	return s
}

func (s *session) fromHost(f []byte)  { s.t.Helper(); s.write(s.FromHost(), encode(f)) }
func (s *session) fromRadio(f []byte) { s.t.Helper(); s.write(s.FromRadio(), encode(f)) }
func (s *session) write(w interface{ Write([]byte) (int, error) }, p []byte) {
	s.t.Helper()
	if n, err := w.Write(p); n != len(p) || err != nil {
		s.t.Fatalf("wrote %d of %d, %v", n, len(p), err)
	}
}

// frames is every good frame in a stream.
func frames(t testing.TB, raw []byte) (out [][]byte) {
	t.Helper()
	var l lane
	l.feed(raw, func([]byte) (bool, bool) { return false, true }, func(f []byte) verdict {
		out = append(out, bytes.Clone(f))
		return verdict{}
	})
	return out
}

func (s *session) onlyRadio() []byte { s.t.Helper(); return s.only(&s.radioGot.lockedBuffer) }
func (s *session) onlyHost() []byte  { s.t.Helper(); return s.only(s.hostGot) }
func (s *session) only(b *lockedBuffer) []byte {
	s.t.Helper()
	f := frames(s.t, b.take())
	if len(f) != 1 {
		s.t.Fatalf("%d frames, want 1", len(f))
	}
	return f[0]
}

func testKey(n int) []byte { return bytes.Repeat([]byte{byte(n), byte(n >> 8), 0x5a, 0xa5}, 4) }

var testAddress = [8]byte{1, 2, 3, 4, 5, 6, 7, 8}

// keys sets the keys for key index n as OpenThread's host does: testKey(n) and its neighbors, then the
// address.
func (s *session) keys(n int) {
	s.t.Helper()
	f := []byte{0x82, 3, 0x80, 0x10, 8, byte(n)}
	for _, k := range []int{n - 1, n, n + 1} {
		f = append(append(f, 16, 0), testKey(k)...)
	}
	s.fromHost(f)
	s.fromHost(append([]byte{0x83, 3, 0x34}, testAddress[:]...))
	s.radioGot.Reset()
}

func (s *session) counter(n uint32, onlyUp ...bool) {
	s.t.Helper()
	f := binary.LittleEndian.AppendUint32([]byte{0x84, 3, 0x81, 0x10}, n)
	for _, u := range onlyUp {
		f = append(f, map[bool]byte{false: 0, true: 1}[u])
	}
	s.fromHost(f)
	s.radioGot.Reset()
}

const txAt = 3 + 2 // where the air frame starts in a frame to send

// txFrame is a data frame of size bytes for the radio to secure, as OpenThread's host sends it. seed is what
// is in it.
func (s *session) txFrame(size int, seed byte) []byte {
	air := append([]byte{0x69, 0x98, seed, 0xce, 0xfa, 1, 0, 2, 0, 0x0d}, make([]byte, size-10)...)
	for i := 15; i < size-6; i++ {
		air[i] = seed + byte(i)
	}
	f := append([]byte{0x85, 3, 0x71}, byte(size), 0)
	f = append(f, air...)
	return append(f, 25, 4, 15, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 25, 0x7f)
}

// numbered marks a frame to send as one the host has put the key index and counter in.
func numbered(f []byte, index byte, counter uint32) []byte {
	f = bytes.Clone(f)
	binary.LittleEndian.PutUint32(f[txAt+10:], counter)
	f[txAt+14] = index
	f[txAt+int(f[3])+metaNumbered] = 1
	f[txAt+int(f[3])+metaRetransmission] = 1
	return f
}

type airFrame struct {
	index   byte
	counter uint32
}

// sentOut checks the one frame the radio got: it is f, secured rightly with key testKey(index).
func (s *session) sentOut(f []byte) airFrame {
	s.t.Helper()
	got := s.onlyRadio()
	size := int(f[3])
	air, meta := got[txAt:txAt+size], got[txAt+size:]
	a := airFrame{air[14], binary.LittleEndian.Uint32(air[10:])}
	if meta[metaNumbered] != 1 || meta[metaSecured] != 1 {
		s.t.Fatalf("not marked as done: % x", meta)
	}
	want := bytes.Clone(f[txAt : txAt+size])
	copy(want[10:15], air[10:15])
	block, _ := aes.NewCipher(testKey(int(a.index)))
	at, _ := findSecurity(want)
	at.seal(block, testAddress, want)
	if !bytes.Equal(want, air) {
		s.t.Fatalf("on the air % x\nwant % x", air, want)
	}
	return a
}

// send has f sent and answers with what it was numbered.
func (s *session) send(f []byte) airFrame {
	s.t.Helper()
	s.fromHost(f)
	return s.sentOut(f)
}

func (s *session) want(got airFrame, index byte, counter uint32) {
	s.t.Helper()
	if got != (airFrame{index, counter}) {
		s.t.Errorf("numbered %+v, want index %d, counter %d", got, index, counter)
	}
}

// spellings are the ways a number may be written that OpenThread's decoder (spinel_packed_uint_decode) reads as
// the same one: with needless bytes, and with bits past the 32nd in a fifth, which it loses.
func spellings(v byte) [][]byte {
	return [][]byte{{v}, {v | 0x80, 0}, {v | 0x80, 0x80, 0}, {v | 0x80, 0x80, 0x80, 0x80, 0}, {v | 0x80, 0x80, 0x80, 0x80, 0x70}}
}

// However the host writes "send this frame", it does not reach the radio unsecured.
func TestEveryWayToWriteASendIsSecured(t *testing.T) {
	for _, header := range []byte{0x85, 0xc5} { // the radio does not look at the second bit
		for _, cmd := range spellings(cmdSet) {
			for _, prop := range spellings(propStreamRaw) {
				s := newSession(t, NewCounters())
				s.keys(3)
				f := s.txFrame(60, 1)
				written := slices.Concat([]byte{header}, cmd, prop, f[3:])
				for p := range slices.Chunk(encode(written), 1) { // the worst pieces
					s.write(s.FromHost(), p)
				}
				got := frames(t, s.radioGot.take())
				if len(got) != 1 {
					t.Errorf("% x: %d frames went on", written[:len(written)-len(f)+3], len(got))
					continue
				}
				head := len(written) - len(f) + 3
				if !bytes.Equal(got[0][:head], written[:head]) {
					t.Errorf("% x became % x", written[:head], got[0][:head])
				}
				s.fromRadio([]byte{0x81, 6, 0, 0}) // no one's result
				s.radioGot.b.Write(encode(append(bytes.Clone(f[:3]), got[0][head:]...)))
				if bytes.Contains(got[0], f[txAt+15:txAt+54]) {
					t.Fatalf("% x: in the clear", written[:head])
				}
				s.sentOut(f)
			}
		}
	}
	// Another interface told to reset is the radio reset.
	s := newSession(t, NewCounters())
	s.keys(3)
	s.fromHost([]byte{0x90, 1, 2})
	s.radioGot.Reset()
	s.fromHost(s.txFrame(60, 1))
	if got := frames(t, s.radioGot.take()); len(got) != 0 {
		t.Error("still secured with the keys from before a reset")
	}
	// The other interfaces of a radio that has several have keys of their own, which are not kept here.
	for _, header := range []byte{0x95, 0xa5, 0xb5, 0xf5} {
		s := newSession(t, NewCounters())
		s.keys(3)
		f := s.txFrame(60, 1)
		f[0] = header
		s.fromHost(f)
		if got := frames(t, s.radioGot.take()); len(got) != 0 {
			t.Errorf("interface of % x: went on in the clear", header)
		}
		f[txAt+60+metaSecured] = 1
		s.fromHost(f)
		if got := s.onlyRadio(); !bytes.Equal(got, f) {
			t.Errorf("interface of % x: one the host secured was changed", header)
		}
	}
}

// A frame too long to be looked at does not go on if it is one that has to be.
func TestALongSendIsDropped(t *testing.T) {
	s := newSession(t, NewCounters())
	s.keys(3)
	long := append(s.txFrame(60, 1), make([]byte, 2*frameMost)...)
	for p := range slices.Chunk(encode(long), 100) {
		s.write(s.FromHost(), p)
	}
	if got := s.radioGot.take(); len(bytes.Trim(got, "\x7e")) != 0 {
		t.Errorf("%d bytes of it went on", len(got))
	}
	s.want(s.send(s.txFrame(60, 2)), 3, 0) // the next is read again
	other := encode(append([]byte{0x81, 3, 0x20}, make([]byte, 2*frameMost)...))
	s.write(s.FromHost(), other)
	if got := s.radioGot.take(); !bytes.Equal(got, other) {
		t.Errorf("a long frame of another kind: %d bytes of %d", len(got), len(other))
	}
}

// Refusals are answered in their order, and by the time the write returns.
func TestRefusalsAreAnsweredInOrder(t *testing.T) {
	for range 200 {
		s := newSession(t, NewCounters())
		var all, want []byte
		for tid := byte(1); tid < 16; tid++ {
			f := s.txFrame(60, 1) // no key
			f[0] = 0x80 | tid
			all = append(all, encode(f)...)
			want = append(want, encode([]byte{0x80 | tid, 6, 0, 0x8b, 0x80, 1, 0, 0})...)
		}
		s.write(s.FromHost(), all)
		if got := s.hostGot.take(); !bytes.Equal(got, want) {
			t.Fatalf("got % x\nwant % x", got, want)
		}
	}
}

// Nothing is written once a session is closed, whatever was still to be said.
func TestNothingAfterClose(t *testing.T) {
	was := bootWait
	defer func() { bootWait = was }()
	for i := range 300 {
		bootWait = time.Duration(i) * time.Microsecond
		s := newSession(t, NewCounters())
		s.first = false
		s.fromHost([]byte{0x80, 1, 2})
		s.fromRadio([]byte{0x80, 6, 0, 112}) // kept back: the timer has it
		s.fromHost(s.txFrame(60, 1))         // refused
		s.Close()
		n := len(s.hostGot.take())
		time.Sleep(200 * time.Microsecond)
		s.say([]byte{flag, 1, flag})
		if late := s.hostGot.take(); len(late) != 0 {
			t.Fatalf("%d bytes, and % x after the end", n, late)
		}
		if _, err := s.FromRadio().Write([]byte{flag}); err == nil {
			t.Fatal("a write after the end went through")
		}
	}
}

// stuckWriter is a host that does not read.
type stuckWriter struct{ in, out chan struct{} }

func (w stuckWriter) Write(p []byte) (int, error) { w.in <- struct{}{}; <-w.out; return len(p), nil }

func TestAHostThatDoesNotReadCostsNoMemory(t *testing.T) {
	s := newSession(t, NewCounters())
	w := stuckWriter{make(chan struct{}, 9), make(chan struct{})}
	s.toHost = w
	done := make(chan struct{})
	go func() { defer close(done); _, _ = s.FromRadio().Write(encode([]byte{0x80, 6, 0x20, 1})) }()
	<-w.in
	for range 20000 {
		s.fromHost(s.txFrame(60, 1)) // refused
	}
	s.pendMu.Lock()
	n := len(s.pending)
	s.pendMu.Unlock()
	if n == 0 || n > 4096 {
		t.Errorf("%d bytes are waiting for the host", n)
	}
	close(w.out)
	<-done
	s.Close()
}

// Everything else is the same bytes, in pieces of any size, good frames, bad ones and noise alike.
func TestTheRestIsUntouched(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	random := make([]byte, 200000)
	r.Read(random)
	mostlyFlags := make([]byte, 100000)
	for i := range mostlyFlags {
		mostlyFlags[i] = []byte{flag, flag, escape, 0x81, 3, 6, 0x71, 0, byte(r.Intn(256))}[r.Intn(9)]
	}
	bad := encode([]byte{0x81, 6, 0x8b, 0x24, 0x1f})
	bad[4] ^= 1
	streams := map[string][]byte{
		"text":                  bytes.Repeat([]byte("this is not Spinel at all\n"), 1000),
		"random":                random,
		"flags and beginnings":  mostlyFlags,
		"a broken answer":       bad,
		"a very long frame":     append(append(encode([]byte{0x81, 3, 0x20})[:4], make([]byte, 50000)...), flag),
		"another interface":     encode([]byte{0x91, 6, 0x8b, 0x24, 0x1f}),
		"spelled out at length": slices.Concat(encode([]byte{0x81, 0x83, 0, 0x20, 1}), encode([]byte{0x81, 0x86, 0x80, 0, 0x20, 1})),
		"escapes nobody needs":  {flag, 0x81, escape, 0x22, 0x01, 0x1f, flag, flag, escape, flag, 1, 2, flag},
		"a frame to send, and nobody asked for the abilities": encode((&session{}).txFrame(60, 1)),
		"no start":               {0x81, 6, 0x8b, 0x24, 0x1f, 1, 1},
		"an empty RADIO_CAPS":    encode([]byte{0x81, 6, 0x8b, 0x24}),
		"an endless number":      encode([]byte{0x81, 6, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 1}),
		"RADIO_CAPS, all there":  encode([]byte{0x81, 6, 0x8b, 0x24, 0xff, 1}),
		"RADIO_CAPS from a host": encode([]byte{0x81, 3, 0x8b, 0x24, 0x1f}),
	}
	for name, stream := range streams {
		s := quiet(t, NewCounters())
		s.first = true
		// The end lets go of what is held.
		stream = append(bytes.Clone(stream), flag)
		if name == "no start" {
			stream = stream[:len(stream)-1]
		}
		for p := stream; len(p) > 0; {
			n := min(len(p), 1+r.Intn(300))
			s.write(s.FromHost(), p[:n])
			s.write(s.FromRadio(), p[:n])
			p = p[n:]
		}
		if got := s.radioGot.take(); !bytes.Equal(got, stream) {
			t.Errorf("%s: the radio got something else (%d bytes, want %d)", name, len(got), len(stream))
		}
		if name == "random" || name == "flags and beginnings" {
			continue // the radio's side is below: noise may hold a true message
		}
		if got := s.hostGot.take(); !bytes.Equal(got, stream) {
			t.Errorf("%s: the host got something else (%d bytes, want %d)", name, len(got), len(stream))
		}
	}
}

// What is not Spinel is not kept waiting for an end that never comes.
func TestNothingIsHeldForLong(t *testing.T) {
	s := quiet(t, NewCounters())
	for _, p := range [][]byte{[]byte("hello"), {flag, 'x', 'y'}, {flag, 0x81, 2, 0x71}, {flag, 0x81, 3, 0x20}} {
		s.write(s.FromHost(), p)
		if got := s.radioGot.take(); !bytes.Equal(got, p) {
			t.Errorf("% x: % x went on", p, got)
		}
	}
}

func TestTheAbilities(t *testing.T) {
	s := quiet(t, NewCounters())
	s.fromRadio([]byte{0x83, 6, 0x8b, 0x24, 0x1f})
	if got, want := s.onlyHost(), []byte{0x83, 6, 0x8b, 0x24, 0x7f}; !bytes.Equal(got, want) {
		t.Errorf("% x, want % x", got, want)
	}
	s = quiet(t, NewCounters())
	s.fromRadio([]byte{0x83, 6, 0x8b, 0x24, 0x9f, 1})
	if got, want := s.onlyHost(), []byte{0x83, 6, 0x8b, 0x24, 0xff, 1}; !bytes.Equal(got, want) {
		t.Errorf("% x, want % x", got, want)
	}
}

func TestSecuring(t *testing.T) {
	s := newSession(t, NewCounters())
	s.keys(3)
	s.counter(1000)
	for i := range uint32(5) {
		s.want(s.send(s.txFrame(24+20*int(i), byte(i))), 3, 1000+i)
	}
	s.counter(900, true) // only if higher
	s.want(s.send(s.txFrame(60, 9)), 3, 1005)
	s.counter(2000, true)
	s.want(s.send(s.txFrame(60, 10)), 3, 2000)

	// One the host secured, and one that needs none, go as they are.
	done := numbered(s.txFrame(60, 11), 3, 5000)
	done[txAt+60+metaSecured] = 1
	open := s.txFrame(60, 12)
	open[txAt] = 0x61
	for _, f := range [][]byte{done, open} {
		s.fromHost(f)
		if got := s.onlyRadio(); !bytes.Equal(got, f) {
			t.Errorf("% x became % x", f, got)
		}
	}
	// But the host's counter is used up.
	s.want(s.send(s.txFrame(60, 13)), 3, 5001)
}

// A key and a counter are never used for two frames, whatever the host does.
func TestNoCounterTwice(t *testing.T) {
	used := NewCounters()
	s := newSession(t, used)
	s.keys(3)
	s.counter(100)
	s.want(s.send(s.txFrame(60, 1)), 3, 100)
	s.want(s.send(s.txFrame(60, 2)), 3, 101)

	// Set back.
	s.counter(0)
	s.want(s.send(s.txFrame(60, 3)), 3, 102)

	// A new key starts at 0, and the old one goes on where it was when it comes back.
	s.keys(4)
	s.counter(0)
	s.want(s.send(s.txFrame(60, 4)), 4, 0)
	s.keys(3)
	s.counter(0)
	s.want(s.send(s.txFrame(60, 5)), 3, 103)

	// The same frame again keeps its counter: it is the same bytes on the air.
	first := s.txFrame(60, 6)
	s.fromHost(first)
	air := s.onlyRadio()[txAt:][:60]
	s.fromHost(numbered(first, 3, 104))
	if again := s.onlyRadio()[txAt:][:60]; !bytes.Equal(again, air) {
		t.Errorf("sent again it is % x, was % x", again, air)
	}
	// Rebuilt a little differently, it gets another.
	other := bytes.Clone(first)
	other[txAt] |= 1 << 4 // more waiting
	s.want(s.send(numbered(other, 3, 104)), 3, 105)
	// As does one whose number was used for a frame no longer known, or never seen.
	s.want(s.send(numbered(s.txFrame(60, 7), 3, 50)), 3, 106)
	// One the host numbered ahead is taken at its word, once.
	s.want(s.send(numbered(s.txFrame(60, 8), 3, 200)), 3, 200)
	s.want(s.send(numbered(s.txFrame(60, 9), 3, 200)), 3, 201)
	// A sleeping child's frame from before the key changed goes under the old key.
	old := s.txFrame(60, 10)
	s.want(s.send(old), 3, 202)
	s.keys(4)
	s.want(s.send(numbered(old, 3, 202)), 3, 202)
	// From two keys ago it is numbered anew.
	s.keys(5)
	s.counter(0)
	s.want(s.send(numbered(old, 3, 202)), 5, 0)

	// The radio started again, and the host sets it up from a counter it wrote down long ago.
	s.keys(3)
	s.fromRadio([]byte{0x80, 6, 0, 114})
	s.keys(3)
	s.counter(0)
	s.want(s.send(s.txFrame(60, 11)), 3, 203)

	// Another client, with the same network.
	s.Close()
	s = newSession(t, used)
	s.keys(3)
	s.counter(10)
	s.want(s.send(s.txFrame(60, 12)), 3, 204)
	s.want(s.send(numbered(s.txFrame(60, 11), 3, 203)), 3, 203) // the very same as before
	s.want(s.send(numbered(s.txFrame(60, 99), 3, 203)), 3, 205)

	// The radio used some itself, for secured acknowledgments.
	rx := []byte{0x80, 6, 0x71, 5, 0, 1, 2, 3, 4, 5, 0xd8, 0x80, flagAckedSecure, 0,
		10, 0, 25, 255, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 5, 0, 3, 0x2c, 1, 0, 0} // key 3, counter 300
	s.fromRadio(rx)
	s.want(s.send(s.txFrame(60, 13)), 3, 301)
}

// Any mix of what a host may do: no key and counter ever cover two different frames.
func TestNoCounterTwiceAtRandom(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	used := NewCounters()
	seen := map[airFrame]string{}
	s := newSession(t, used)
	s.keys(10)
	secured := 0
	for range 20000 {
		switch r.Intn(12) {
		case 0:
			s.keys(9 + r.Intn(4))
		case 1:
			s.counter(uint32(r.Intn(3000)))
		case 2:
			s.counter(uint32(r.Intn(3000)), true)
		case 3:
			if r.Intn(20) == 0 {
				s.Close()
				s = newSession(t, used)
				s.keys(10)
			}
		default:
			f := s.txFrame(30+r.Intn(3), byte(r.Intn(4)))
			if r.Intn(2) == 0 {
				f = numbered(f, byte(9+r.Intn(4)), uint32(r.Intn(6000)))
			}
			s.fromHost(f)
			got := s.onlyRadio()
			air := string(got[txAt:][:int(got[3])])
			k := airFrame{air[14], binary.LittleEndian.Uint32([]byte(air)[10:])}
			if was, ok := seen[k]; ok && was != air {
				t.Fatalf("%+v covers two frames", k)
			}
			seen[k] = air
			secured++
		}
	}
	if secured < 1000 {
		t.Errorf("only %d frames", secured)
	}
}

// A frame that can't be secured is not sent, and the host is told it was given up.
func TestRefusing(t *testing.T) {
	broken := func(s *session) []byte { f := s.txFrame(60, 1); f[txAt+9] = 0x08; return f }
	for name, v := range map[string]struct {
		set   func(*session)
		frame func(*session) []byte
	}{
		"no key":           {func(s *session) { s.keys(1); s.fromRadio([]byte{0x80, 6, 0, 114}); s.hostGot.Reset() }, nil},
		"after a reset":    {func(s *session) { s.keys(1); s.fromHost([]byte{0x80, 1, 2}); s.radioGot.Reset() }, nil},
		"used up":          {func(s *session) { s.keys(1); s.counter(0xffffffff) }, nil},
		"level 0":          {func(s *session) { s.keys(1) }, broken},
		"nothing after it": {func(s *session) { s.keys(1) }, func(s *session) []byte { return s.txFrame(60, 1)[:txAt+61] }},
	} {
		s := newSession(t, NewCounters())
		s.first = true
		v.set(s)
		f := s.txFrame(60, 1)
		if v.frame != nil {
			f = v.frame(s)
		}
		s.fromHost(f)
		if got := frames(t, s.radioGot.take()); len(got) != 0 {
			t.Errorf("%s: the radio got % x", name, got)
		}
		var got []byte
		for range 200 {
			if got = append(got, s.hostGot.take()...); len(got) > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if want := encode([]byte{0x85, 6, 0, 0x8b, 0x80, 1, 0, 0}); !bytes.Equal(got, want) {
			t.Errorf("%s: the host got % x, want % x", name, got, want)
		}
		if n := s.Close().Refused; n != 1 {
			t.Errorf("%s: %d refused", name, n)
		}
	}
}

// Our own answer never lands inside one of the radio's frames.
func TestAnAnswerWaitsForTheEndOfAFrame(t *testing.T) {
	s := newSession(t, NewCounters())
	rx := encode([]byte{0x80, 6, 0x71, 5, 0, 1, 2, 3, 4, 5})
	s.write(s.FromRadio(), rx[:6])
	own := encode([]byte{0x85, 6, 0, 1, 0, 0})
	s.say(own)
	if got := s.hostGot.take(); !bytes.Equal(got, rx[:6]) {
		t.Fatalf("the host got % x", got)
	}
	s.write(s.FromRadio(), rx[6:])
	if got, want := s.hostGot.take(), slices.Concat(rx[6:], own); !bytes.Equal(got, want) {
		t.Errorf("then % x, want % x", got, want)
	}
}

// The host's question for the radio's time is answered here, and the radio, which would end itself, never has it.
func TestTheRadiosTime(t *testing.T) {
	was := radioNow
	defer func() { radioNow = was }()
	radioNow = func() uint64 { return 0x7e7d11f8 }       // every byte of it escaped
	real := unhex(t, "7e830282100000000000000000fee77e") // Home Assistant's border router's, off the line
	before, after := encode([]byte{0x81, 2, 0x20}), encode([]byte{0x82, 2, 0x21})
	for name, c := range map[string]struct {
		ask    []byte
		header byte
	}{
		"as it was":         {real, 0x83},
		"no payload":        {encode([]byte{0x83, 2, 0x82, 0x10}), 0x83},
		"another interface": {encode([]byte{0xb5, 2, 0x82, 0x10}), 0xb5},
		"no transaction":    {encode([]byte{0x80, 2, 0x82, 0x10}), 0x80},
		"spelled at length": {encode([]byte{0x8f, 0x82, 0x80, 0, 0x82, 0x90, 0x80, 0}), 0x8f},
	} {
		want := encode([]byte{c.header, 6, 0x82, 0x10, 0xf8, 0x11, 0x7d, 0x7e, 0, 0, 0, 0})
		stream := slices.Concat(before, c.ask, after)
		for size := 1; size <= len(stream); size++ {
			s := newSession(t, NewCounters())
			for p := range slices.Chunk(stream, size) {
				s.write(s.FromHost(), p)
			}
			if got := s.hostGot.take(); !bytes.Equal(got, want) {
				t.Fatalf("%s, by %d: the host got % x, want % x", name, size, got, want)
			}
			if got, want := frames(t, s.radioGot.take()), frames(t, slices.Concat(before, after)); !slices.EqualFunc(got, want, bytes.Equal) {
				t.Fatalf("%s, by %d: the radio got % x", name, size, got)
			}
		}
	}

	// Asked in the middle of a frame of the radio's: after that one, and before the next.
	s := newSession(t, NewCounters())
	rx, next := encode([]byte{0x80, 6, 0x71, 5, 0, 1, 2, 3, 4, 5}), encode([]byte{0x80, 6, 0x20, 1})
	s.write(s.FromRadio(), rx[:6])
	s.write(s.FromHost(), real)
	s.write(s.FromRadio(), rx[6:])
	s.write(s.FromRadio(), next)
	want := slices.Concat(rx, encode([]byte{0x83, 6, 0x82, 0x10, 0xf8, 0x11, 0x7d, 0x7e, 0, 0, 0, 0}), next)
	if got := s.hostGot.take(); !bytes.Equal(got, want) {
		t.Errorf("the host got % x, want % x", got, want)
	}
}

func TestTheClock(t *testing.T) {
	a := radioNow()
	time.Sleep(20 * time.Millisecond)
	if d := uint32(radioNow() - a); d < 20000 || d > 5e6 {
		t.Errorf("%d microseconds went by in 20 ms", d)
	}
}

func TestSendTime(t *testing.T) {
	s := newSession(t, NewCounters())
	s.keys(1)
	f := s.txFrame(60, 1)
	at := txAt + 60 + metaDelay
	copy(f[at:], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	s.fromHost(f)
	got := s.onlyRadio()
	if !bytes.Equal(got[at:], append(make([]byte, 8), f[at+8:]...)) {
		t.Errorf("after the frame: % x", got[at:])
	}
	if st := s.Close(); st.Timed != 1 || st.Secured != 1 {
		t.Errorf("%+v", st)
	}
}

// OpenThread's program puts the key index and counter in the result (ncp_base_radio.cpp, LinkRawTransmitDone).
// One that does is left alone, and one that does not is helped.
func TestTheResult(t *testing.T) {
	ack := []byte{5, 0, 2, 0, 1, 0, 0, 0xd8, 0x80, 0, 0}
	for name, v := range map[string]struct{ from, to []byte }{
		"sent, all there": {
			slices.Concat([]byte{0x85, 6, 0, 0, 1, 1}, ack, []byte{3, 7, 0, 0, 0}),
			slices.Concat([]byte{0x85, 6, 0, 0, 1, 1}, ack, []byte{3, 7, 0, 0, 0})},
		"sent, not there": {
			slices.Concat([]byte{0x85, 6, 0, 0, 1, 0}, ack),
			slices.Concat([]byte{0x85, 6, 0, 0, 1, 1}, ack, []byte{3, 7, 0, 0, 0})},
		"no answer, not there": {[]byte{0x85, 6, 0, 19, 0, 0}, []byte{0x85, 6, 0, 19, 0, 1, 3, 7, 0, 0, 0}},
		"never went out":       {[]byte{0x85, 6, 0, 4}, []byte{0x85, 6, 0, 4}},
		"of something else":    {[]byte{0x86, 6, 0, 0, 1, 0}, []byte{0x86, 6, 0, 0, 1, 0}},
	} {
		s := newSession(t, NewCounters())
		s.keys(3)
		s.counter(7)
		s.want(s.send(s.txFrame(60, 1)), 3, 7)
		s.fromRadio(v.from)
		if got := s.onlyHost(); !bytes.Equal(got, v.to) {
			t.Errorf("%s: % x, want % x", name, got, v.to)
		}
		if name == "of something else" {
			continue
		}
		// Once: the transaction is over.
		s.fromRadio([]byte{0x85, 6, 0, 0, 1, 0})
		if got := s.onlyHost(); !bytes.Equal(got, []byte{0x85, 6, 0, 0, 1, 0}) {
			t.Errorf("%s: the next answer became % x", name, got)
		}
	}
}

func TestTheRadiosStart(t *testing.T) {
	was := bootWait
	defer func() { bootWait = was }()
	bootWait = 50 * time.Millisecond
	started := []byte{0x80, 6, 0, 112}
	reset := []byte{0x80, 1, 2}

	// The host has said nothing yet: kept from it for good.
	s := quiet(t, NewCounters())
	s.fromRadio(started)
	s.fromHost(reset)
	time.Sleep(3 * bootWait)
	if got := frames(t, s.hostGot.take()); len(got) != 0 {
		t.Errorf("the host got % x", got)
	}
	s.fromRadio(started) // the answer
	s.onlyHost()

	// The host was quicker than the program: it gets the second only.
	s = quiet(t, NewCounters())
	s.fromHost(reset)
	s.fromRadio(started)
	s.fromRadio([]byte{0x80, 6, 0, 114})
	time.Sleep(3 * bootWait)
	if got := s.onlyHost(); got[3] != 114 {
		t.Errorf("the host got % x", got)
	}

	// No second comes: the first was the answer.
	s = quiet(t, NewCounters())
	s.fromHost(reset)
	s.fromRadio(started)
	time.Sleep(3 * bootWait)
	if got := s.onlyHost(); !bytes.Equal(got, started) {
		t.Errorf("the host got % x", got)
	}

	// Any other first message goes through, and a later start does.
	s = quiet(t, NewCounters())
	s.fromRadio([]byte{0x81, 6, 1, 4, 3})
	s.onlyHost()
	s.fromRadio(started)
	s.onlyHost()
}

func TestTheKeysAreWiped(t *testing.T) {
	s := newSession(t, NewCounters())
	s.keys(1)
	raw, dec := s.up.raw[:cap(s.up.raw)], s.up.dec[:cap(s.up.dec)]
	s.Close()
	if s.tx.keyed || s.tx.curr.block != nil || bytes.ContainsFunc(append(raw, dec...), func(r rune) bool { return r != 0 }) {
		t.Error("something is left")
	}
}

// Both ways at once, for the race detector. The host here waits for its answers as a real one does, which has at
// most fifteen frames on their way: without that, a box that stalls the reader fills pendingMost, and what is
// past it is left out by design.
func TestBothWaysAtOnce(t *testing.T) {
	s := newSession(t, NewCounters())
	s.keys(1)
	var wg sync.WaitGroup
	wg.Go(func() {
		behind := func() bool {
			s.pendMu.Lock()
			defer s.pendMu.Unlock()
			return len(s.pending) > pendingMost/2
		}
		for i := range 2000 {
			for behind() {
				time.Sleep(50 * time.Microsecond)
			}
			f := s.txFrame(60, byte(i))
			if i%10 == 0 {
				f[txAt+9] = 0x08 // refused
			}
			if i%10 == 5 {
				_, _ = s.FromHost().Write(encode([]byte{0x83, 2, 0x82, 0x10}))
			}
			_, _ = s.FromHost().Write(encode(f))
		}
	})
	wg.Go(func() {
		for range 2000 {
			_, _ = s.FromRadio().Write(encode([]byte{0x80, 6, 0x71, 5, 0, 1, 2, 3, 4, 5}))
			_, _ = s.FromRadio().Write(encode([]byte{0x85, 6, 0, 0, 0, 1}))
		}
	})
	wg.Wait()
	for range 200 {
		if !s.waiting() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(frames(t, s.hostGot.take())); n != 4400 {
		t.Errorf("the host got %d whole frames, want 4400", n)
	}
	if n := len(frames(t, s.radioGot.take())); n != 1800 {
		t.Errorf("the radio got %d whole frames, want 1800", n)
	}
	s.Close()
}

// Nothing either side sends can bring it down, nothing is held past the end of a frame, and no frame that needs
// securing goes out without.
func FuzzBridge(f *testing.F) {
	s := newSession(f, NewCounters())
	key := []byte{0x82, 3, 0x80, 0x10, 8, 1}
	for i := range 3 {
		key = append(append(key, 16, 0), testKey(i)...)
	}
	f.Add(encode(s.txFrame(60, 1)), encode([]byte{0x85, 6, 0, 0, 1, 0}), uint8(7), true)
	f.Add(encode(key), encode([]byte{0x80, 6, 0x71, 5, 0, 1, 2, 3, 4, 5, 0xd8, 0x80, 0x20, 0, 0, 0, 0, 0, 5, 0, 1, 2, 3, 4, 5}), uint8(3), true)
	f.Add([]byte{0x85, 3, 0x71, 9, 0, 9, 0x20, 0x0d}, []byte{0x81, 6, 0x8b, 0x24, 0x1f}, uint8(1), false)
	f.Add(unhex(f, "7e830282100000000000000000fee77e"), []byte{}, uint8(5), true)
	f.Add([]byte{0xb3, 0x82, 0, 0x82, 0x90, 0}, []byte{0x80, 6, 0x20, 1}, uint8(2), false)
	f.Fuzz(func(t *testing.T, host, radio []byte, piece uint8, framed bool) {
		s := newSession(t, NewCounters())
		s.keys(1)
		if !framed { // the fuzzer can't work out the check by itself
			host, radio = encode(host), encode(radio)
		}
		n := int(piece) + 1
		for p := range slices.Chunk(host, n) {
			_, _ = s.FromHost().Write(p)
		}
		for p := range slices.Chunk(radio, n) {
			_, _ = s.FromRadio().Write(p)
		}
		_, _ = s.FromHost().Write([]byte{flag})
		_, _ = s.FromRadio().Write([]byte{flag})
		if len(s.up.raw) != 0 || len(s.down.raw) != 0 {
			t.Error("something is held after the end of a frame")
		}
		if s.radioGot.dead {
			t.Fatal("the radio was asked for its time")
		}
		for _, f := range frames(t, s.radioGot.take()) {
			m, ok := parse(f)
			if !ok || m.cmd != cmdSet || m.prop != propStreamRaw {
				continue
			}
			air, meta, ok := split(f[m.at:])
			_, is := findSecurity(air)
			if !ok || is == notOurs {
				continue
			}
			if is == broken || meta[metaSecured] != 1 {
				t.Fatalf("on the air unsecured: % x", f)
			}
		}
		s.Close()
	})
}

// What parse takes for a frame that has to be seen whole, holds has held back by then, however it is written and
// wherever the stream is cut: else it would go on before it is looked at.
func FuzzHoldsAndParseAgree(f *testing.F) {
	for _, cmd := range [][][]byte{spellings(cmdGet), spellings(cmdSet), spellings(cmdIs)} {
		for _, c := range cmd {
			for _, prop := range [][]byte{{0x71}, {0xf1, 0}, {0x82, 0x10}, {0x82, 0x90, 0}, {0x8b, 0x24}, {0x8b, 0xa4, 0x80, 0x80, 0x70}, {0}, {0x80, 0}} {
				f.Add(slices.Concat([]byte{0x85}, c, prop, []byte{1, 2, 3, 4}))
				f.Add(slices.Concat([]byte{0xf5}, c, prop))
			}
		}
	}
	f.Fuzz(func(t *testing.T, frame []byte) {
		for _, side := range []struct {
			hold  func([]byte) (bool, bool)
			whole [][2]uint32
		}{
			{fromHost, [][2]uint32{{cmdSet, propStreamRaw}, {cmdGet, propTimestamp}}},
			{fromRadio, [][2]uint32{{cmdIs, propRadioCaps}, {cmdIs, propLastStatus}}},
		} {
			m, ok := parse(frame)
			whole := ok && slices.Contains(side.whole, [2]uint32{m.cmd, m.prop})
			held, known := false, false
			sent := binary.LittleEndian.AppendUint16(bytes.Clone(frame), ^fcs(frame)) // as it is on the line
			for n := 1; n <= len(sent) && !known; n++ {
				held, known = side.hold(sent[:n])
			}
			if whole && known && !held {
				t.Fatalf("% x goes on unseen", frame)
			}
			if ok && !whole && held {
				t.Fatalf("% x is held for nothing", frame)
			}
		}
	})
}
