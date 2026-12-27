package spinel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"sync"
)

// Counters is which frame counters each key has been used with. A key and a counter together may secure one
// frame alone: with two, what is in both can be worked out. So this outlives a session, and a counter the host
// sets back, a radio that restarted or another client with the same key do not have one used again.
//
// It holds no key: a key is known by a keyed hash of it, the hash's own key being random and new with each start
// of the daemon.
type Counters struct {
	mu     sync.Mutex
	secret []byte
	next   map[mark]uint64 // the first counter not used yet
	sent   []sent          // the last frames secured, oldest overwritten first
	at     int
}

type mark [16]byte

// sent is a frame that was secured: the same one may go again.
type sent struct {
	key     mark
	counter uint32
	frame   mark
}

const (
	// keysMost is how many keys are remembered. A Thread network has a new one every few weeks. No key is
	// forgotten to make room, for that is what would have a counter used twice: past it, frames are refused.
	keysMost = 4096
	// sentMost is how many frames: a border router has one waiting for each sleeping child, of 511 at most.
	sentMost = 512
)

// NewCounters is one with nothing used yet.
func NewCounters() *Counters {
	c := &Counters{secret: make([]byte, 32), next: map[mark]uint64{}}
	_, _ = rand.Read(c.secret) // it never fails
	return c
}

func (c *Counters) mark(parts ...[]byte) (m mark) {
	h := hmac.New(sha256.New, c.secret)
	for _, p := range parts {
		h.Write(p)
	}
	copy(m[:], h.Sum(nil))
	return m
}

// used notes that a counter is gone, whoever used it.
func (c *Counters) used(key mark, counter uint32) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.note(key, uint64(counter)+1)
}

func (c *Counters) note(key mark, next uint64) bool {
	was, known := c.next[key]
	if !known && len(c.next) >= keysMost {
		return false
	}
	c.next[key] = max(was, next)
	return true
}

// take gives the next counter for a frame, from at least up; frame is all of it but the counter and key index.
func (c *Counters) take(key mark, least uint64) (counter uint32, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := max(least, c.next[key])
	if n >= 0xffffffff || !c.note(key, n+1) { // the last one is not to be used (802.15.4, 9.2.2)
		return 0, false
	}
	return uint32(n), true
}

// again is whether a frame may go with a counter its sender chose: one not used yet, or the very same frame.
func (c *Counters) again(key mark, counter uint32, frame mark) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if uint64(counter) >= c.next[key] {
		return counter != 0xffffffff && c.note(key, uint64(counter)+1)
	}
	for _, s := range c.sent {
		if s.key == key && s.counter == counter {
			return s.frame == frame
		}
	}
	return false
}

func (c *Counters) remember(s sent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range c.sent {
		if o.key == s.key && o.counter == s.counter {
			return // the same frame once more
		}
	}
	if len(c.sent) < sentMost {
		c.sent = append(c.sent, s)
		return
	}
	c.sent[c.at] = s
	c.at = (c.at + 1) % sentMost
}

// key is one of the network's keys, ready for use.
type key struct {
	block cipher.Block
	mark  mark
}

// transmitter is what OpenThread's radio program keeps for securing frames (SubMac), and what it does with it.
type transmitter struct {
	used *Counters

	keyed            bool
	index            byte // the current key's
	prev, curr, next key
	counter          uint64 // the next one, as the host and what was sent since have it
	addressed        bool
	address          [8]byte // as it is written, most significant byte first

	waiting [16]pending // by transaction
}

type pending struct {
	is      bool
	index   byte
	counter uint32
}

// reset is the radio having forgotten everything.
func (t *transmitter) reset() { *t = transmitter{used: t.used} }

func (t *transmitter) setAddress(v []byte) {
	if len(v) >= 8 {
		copy(t.address[:], v)
		t.addressed = true
	}
}

// setKeys is RCP_MAC_KEY: the key id mode, the key index, and three keys with their lengths. As with the radio
// program, one that is not right changes nothing. Mode 1 is written 8 (its place in a frame) by the hosts of
// today and may come to be written 1 (radio_spinel.cpp).
func (t *transmitter) setKeys(v []byte) {
	const each = 2 + 16
	if len(v) < 2+3*each || v[0] != 8 && v[0] != 1 || v[1] == 0 || v[1] > 128 {
		return
	}
	var keys [3]key
	for i := range keys {
		k := v[2+i*each:]
		if binary.LittleEndian.Uint16(k) != 16 {
			return
		}
		block, err := aes.NewCipher(k[2:each])
		if err != nil {
			return
		}
		keys[i] = key{block, t.used.mark(k[2:each])}
	}
	t.keyed, t.index = true, v[1]
	t.prev, t.curr, t.next = keys[0], keys[1], keys[2]
}

// setCounter is RCP_MAC_FRAME_COUNTER: the counter, and whether to take it only if it is higher.
func (t *transmitter) setCounter(v []byte) {
	if len(v) < 4 || len(v) > 4 && v[4] > 1 {
		return
	}
	n := uint64(binary.LittleEndian.Uint32(v))
	if len(v) > 4 && v[4] == 1 && n < t.counter {
		return
	}
	t.counter = n
}

// byIndex is the key a key index stands for: the current one or its neighbors. The index runs from 1 to 128.
func (t *transmitter) byIndex(index byte) (key, bool) {
	switch {
	case !t.keyed || index == 0:
	case index == t.index:
		return t.curr, true
	case index == (t.index+126)%128+1:
		return t.prev, true
	case index == t.index%128+1:
		return t.next, true
	}
	return key{}, false
}

// What a frame to send has after its bytes, one byte each up to the send time.
const (
	metaChannel = iota
	metaBackoffs
	metaRetries
	metaCSMA
	metaNumbered // the host has put in the key index and counter (OpenThread: "header updated")
	metaRetransmission
	metaSecured // the host has secured it
	metaDelay
	metaBase = metaDelay + 4
	metaEnd  = metaBase + 4
)

// split is a STREAM_RAW value for sending: the frame, and what comes after it.
func split(value []byte) (frame, meta []byte, ok bool) {
	if len(value) < 2 {
		return nil, nil, false
	}
	n := int(binary.LittleEndian.Uint16(value))
	if n > len(value)-2 {
		return nil, nil, false
	}
	return value[2 : 2+n], value[2+n:], true
}

// dropTime takes the send time out of a frame that has one.
func dropTime(value []byte) bool {
	_, meta, ok := split(value)
	if !ok || len(meta) < metaEnd {
		return false
	}
	set := false
	for i := metaDelay; i < metaEnd; i++ {
		set = set || meta[i] != 0
		meta[i] = 0
	}
	return set
}

type outcome int

const (
	untouched outcome = iota
	secured
	renewed // secured, with another counter than the host had put in
	refused
)

// unsecured is whether a frame is one to secure that the host has not.
func unsecured(value []byte) bool {
	frame, meta, ok := split(value)
	if !ok {
		return false
	}
	_, is := findSecurity(frame)
	return is != notOurs && (len(meta) <= metaSecured || meta[metaSecured] != 1)
}

// secure does for a frame what OpenThread's radio program does (sub_mac.cpp, ProcessTransmitSecurity), in place.
//
// It differs in one thing. The program takes a key index and counter the host has put in on trust. Here they
// are used only if the counter is new, or this is the frame it was used for: the host sends one again that a
// sleeping child did not get, under the same counter, but rebuilt, and it may not come out the same. If it did
// not, it gets a new counter. The child takes that for any other frame.
func (t *transmitter) secure(tid byte, value []byte) outcome {
	frame, meta, ok := split(value)
	if !ok {
		return untouched
	}
	at, is := findSecurity(frame)
	if is == notOurs {
		return untouched
	}
	if len(meta) > metaSecured && meta[metaSecured] == 1 {
		// The host did it. Its counter is used up all the same.
		if is == ours {
			if k, ok := t.byIndex(*at.keyIndex(frame)); ok {
				t.used.used(k.mark, binary.LittleEndian.Uint32(at.counter(frame)))
			}
		}
		return untouched
	}
	if is == broken || len(meta) <= metaSecured || meta[metaNumbered] > 1 || meta[metaSecured] > 1 || !t.keyed || !t.addressed {
		return refused
	}
	index, counter := at.keyIndex(frame), at.counter(frame)
	// What tells one frame from another: all of it but where the MIC and the radio's own check go.
	looks := func() mark { return t.used.mark(t.address[:], []byte{byte(len(frame))}, frame[:at.mic]) }
	var look mark
	done, fresh := secured, true
	k, known := t.byIndex(*index)
	if meta[metaNumbered] == 1 {
		done = renewed
		if look = looks(); known && t.used.again(k.mark, binary.LittleEndian.Uint32(counter), look) {
			done, fresh = secured, false
		}
	}
	if fresh {
		k = t.curr
		n, ok := t.used.take(k.mark, t.counter)
		if !ok {
			return refused
		}
		*index = t.index
		binary.LittleEndian.PutUint32(counter, n)
		look = looks()
	}
	n := binary.LittleEndian.Uint32(counter)
	if *index == t.index {
		t.counter = max(t.counter, uint64(n)+1)
	}
	t.used.remember(sent{k.mark, n, look})
	at.seal(k.block, t.address, frame)
	meta[metaNumbered], meta[metaSecured] = 1, 1
	t.waiting[tid] = pending{true, *index, n}
	return done
}

// received takes note of a counter the radio used itself, for a secured acknowledgment, should it do those.
func (t *transmitter) received(value []byte) {
	_, rest, ok := split(value)
	if !ok || len(rest) < 4 || binary.LittleEndian.Uint16(rest[2:])&flagAckedSecure == 0 {
		return
	}
	rest = rest[4:] // signal, noise, flags
	for range 2 {   // what the radio layer has to say, and the vendor's part
		if _, rest, ok = split(rest); !ok {
			return
		}
	}
	mac, _, ok := split(rest)
	if !ok || len(mac) < 5 {
		return
	}
	k, ok := t.byIndex(mac[0])
	if !ok {
		return
	}
	n := binary.LittleEndian.Uint32(mac[1:])
	t.used.used(k.mark, n)
	if mac[0] == t.index {
		t.counter = max(t.counter, uint64(n)+1)
	}
}

// result is the radio's answer to a frame that was secured here: the status, whether more is waiting, whether
// the header was updated, the acknowledgment if there was one, and then the key index and counter. OpenThread's
// program reads those two from the frame. If this one did not, they are put in; nil if there is nothing to do.
func (t *transmitter) result(tid byte, value []byte) []byte {
	p := t.waiting[tid]
	t.waiting[tid] = pending{}
	_, n := uint7(value)
	if !p.is || n == 0 || len(value) < n+2 || value[n+1] != 0 {
		return nil // among them a frame that never went out: the status alone
	}
	out := append([]byte(nil), value...)
	out[n+1] = 1
	out = append(out, p.index)
	return binary.LittleEndian.AppendUint32(out, p.counter)
}
