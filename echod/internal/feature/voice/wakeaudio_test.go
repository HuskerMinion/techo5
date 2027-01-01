package voice

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/activity"
	"github.com/HuskerMinion/techo5/echod/internal/feature/recording"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/realtime"
)

// Every build with a microphone advertises WAKE_WORD_AUDIO (1 << 7) in Features and Offer, with or
// without the speaker bit.
func TestFeaturesAdvertisesWakeWordAudio(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	offerTest(t)
	if Features&featureWakeWordAudio == 0 {
		t.Fatal("Features lacks WAKE_WORD_AUDIO")
	}
	if FeaturesFor(true)&featureWakeWordAudio == 0 || FeaturesFor(false)&featureWakeWordAudio == 0 {
		t.Fatal("FeaturesFor dropped WAKE_WORD_AUDIO")
	}
	if Offer()&featureWakeWordAudio == 0 {
		t.Fatal("Offer lacks WAKE_WORD_AUDIO")
	}
}

// decodedWakeFields parses unknown fields 6-10 from a VoiceAssistantRequest after a proto round trip.
type decodedWakeFields struct {
	seen        map[protowire.Number]bool
	id          string
	audioBytes  uint32
	probability float32
	cutoff      float32
	audioBytes2 uint32
}

func decodeWakeFields(t *testing.T, raw []byte) decodedWakeFields {
	t.Helper()
	out := decodedWakeFields{seen: map[protowire.Number]bool{}}
	for len(raw) > 0 {
		num, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			t.Fatalf("invalid tag: %v", protowire.ParseError(n))
		}
		raw = raw[n:]
		out.seen[num] = true
		switch num {
		case fieldWakeWordID:
			if typ != protowire.BytesType {
				t.Fatalf("field 6 wire type %d, want bytes", typ)
			}
			v, m := protowire.ConsumeString(raw)
			if m < 0 {
				t.Fatalf("field 6: %v", protowire.ParseError(m))
			}
			out.id = v
			raw = raw[m:]
		case fieldWakeWordAudioBytes:
			if typ != protowire.VarintType {
				t.Fatalf("field 7 wire type %d, want varint", typ)
			}
			v, m := protowire.ConsumeVarint(raw)
			if m < 0 {
				t.Fatalf("field 7: %v", protowire.ParseError(m))
			}
			out.audioBytes = uint32(v)
			raw = raw[m:]
		case fieldWakeWordProbability:
			if typ != protowire.Fixed32Type {
				t.Fatalf("field 8 wire type %d, want fixed32", typ)
			}
			v, m := protowire.ConsumeFixed32(raw)
			if m < 0 {
				t.Fatalf("field 8: %v", protowire.ParseError(m))
			}
			out.probability = math.Float32frombits(v)
			raw = raw[m:]
		case fieldWakeWordProbabilityCutoff:
			if typ != protowire.Fixed32Type {
				t.Fatalf("field 9 wire type %d, want fixed32", typ)
			}
			v, m := protowire.ConsumeFixed32(raw)
			if m < 0 {
				t.Fatalf("field 9: %v", protowire.ParseError(m))
			}
			out.cutoff = math.Float32frombits(v)
			raw = raw[m:]
		case fieldWakeWordAudioBytes2:
			if typ != protowire.VarintType {
				t.Fatalf("field 10 wire type %d, want varint", typ)
			}
			v, m := protowire.ConsumeVarint(raw)
			if m < 0 {
				t.Fatalf("field 10: %v", protowire.ParseError(m))
			}
			out.audioBytes2 = uint32(v)
			raw = raw[m:]
		default:
			t.Fatalf("unexpected unknown field %d (type %d)", num, typ)
		}
	}
	return out
}

// VoiceAssistantRequest fields 1-10 survive marshal/unmarshal with exact wire types: field 6 is
// present, field 10 is omitted on single-channel turns, zero fields are omitted, and a request with
// wake word audio off is byte-for-byte identical to today's.
func TestWakeStartRequestWireRoundTrip(t *testing.T) {
	t.Run("dual channel", func(t *testing.T) {
		req := wakeStartRequest(wakeStart{
			phrase:      "okay nabu",
			id:          "okay_nabu",
			audioBytes:  64000,
			audioBytes2: 64000,
			probability: 0.91,
			cutoff:      0.85,
		})
		wireBytes, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var got api.VoiceAssistantRequest
		if err := proto.Unmarshal(wireBytes, &got); err != nil {
			t.Fatal(err)
		}
		if !got.GetStart() || got.GetFlags() != 0 || got.GetWakeWordPhrase() != "okay nabu" {
			t.Fatalf("fields 1-5: start=%v flags=%d phrase=%q", got.GetStart(), got.GetFlags(), got.GetWakeWordPhrase())
		}
		as := got.GetAudioSettings()
		wantAS := audioSettings()
		if as.GetNoiseSuppressionLevel() != wantAS.GetNoiseSuppressionLevel() ||
			as.GetAutoGain() != wantAS.GetAutoGain() ||
			as.GetVolumeMultiplier() != wantAS.GetVolumeMultiplier() {
			t.Fatalf("audio settings: %+v, want %+v", as, wantAS)
		}
		f := decodeWakeFields(t, []byte(got.ProtoReflect().GetUnknown()))
		if !f.seen[fieldWakeWordID] || f.id != "okay_nabu" {
			t.Errorf("field 6 wake_word_id = %q (seen %v)", f.id, f.seen[fieldWakeWordID])
		}
		if !f.seen[fieldWakeWordAudioBytes] || f.audioBytes != 64000 {
			t.Errorf("field 7 wake_word_audio_bytes = %d", f.audioBytes)
		}
		if !f.seen[fieldWakeWordProbability] || f.probability != float32(0.91) {
			t.Errorf("field 8 wake_word_probability = %v", f.probability)
		}
		if !f.seen[fieldWakeWordProbabilityCutoff] || f.cutoff != float32(0.85) {
			t.Errorf("field 9 wake_word_probability_cutoff = %v", f.cutoff)
		}
		if !f.seen[fieldWakeWordAudioBytes2] || f.audioBytes2 != 64000 {
			t.Errorf("field 10 wake_word_audio_bytes2 = %d", f.audioBytes2)
		}
	})

	t.Run("single channel omits field 10", func(t *testing.T) {
		req := wakeStartRequest(wakeStart{
			phrase:      "okay nabu",
			id:          "okay_nabu",
			audioBytes:  32000,
			probability: 0.9,
			cutoff:      0.85,
		})
		wireBytes, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var got api.VoiceAssistantRequest
		if err := proto.Unmarshal(wireBytes, &got); err != nil {
			t.Fatal(err)
		}
		f := decodeWakeFields(t, []byte(got.ProtoReflect().GetUnknown()))
		if !f.seen[fieldWakeWordID] || !f.seen[fieldWakeWordAudioBytes] {
			t.Fatalf("missing required fields 6/7: %+v", f.seen)
		}
		if f.seen[fieldWakeWordAudioBytes2] {
			t.Fatal("field 10 was encoded on a single-channel turn")
		}
	})

	t.Run("zero fields omitted", func(t *testing.T) {
		req := wakeStartRequest(wakeStart{
			phrase:     "okay nabu",
			id:         "okay_nabu",
			audioBytes: 16000,
		})
		wireBytes, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var got api.VoiceAssistantRequest
		if err := proto.Unmarshal(wireBytes, &got); err != nil {
			t.Fatal(err)
		}
		f := decodeWakeFields(t, []byte(got.ProtoReflect().GetUnknown()))
		if f.seen[fieldWakeWordProbability] || f.seen[fieldWakeWordProbabilityCutoff] || f.seen[fieldWakeWordAudioBytes2] {
			t.Fatalf("zero fields were encoded: %+v", f.seen)
		}
	})

	t.Run("wake word audio off matches baseline byte for byte", func(t *testing.T) {
		plain, err := proto.Marshal(&api.VoiceAssistantRequest{
			Start:          true,
			WakeWordPhrase: "okay nabu",
			AudioSettings:  audioSettings(),
		})
		if err != nil {
			t.Fatal(err)
		}
		off, err := proto.Marshal(wakeStartRequest(wakeStart{phrase: "okay nabu"}))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(off, plain) {
			t.Fatalf("request with wake word audio off differs:\n got %x\nwant %x", off, plain)
		}
	})
}

// SubscribeVoiceAssistantRequest flag 8 turns wake word audio on and off on the same connection, and
// closing or unsubscribing an older connection never clobbers a newer connection's state.
func TestSubscribeWakeWordAudioFlag(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	v := &Voice{vs: &esphome.VoiceSatellite{}}
	v.turn = newConversation(v.vs)
	ctx := context.Background()
	c1 := new(esphome.Conn)
	c2 := new(esphome.Conn)

	// Subscribe without bit 8: off.
	if err := v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1}); err != nil {
		t.Fatal(err)
	}
	if v.turn.wakeWordAudio.Load() {
		t.Fatal("wake word audio turned on without flag 8")
	}

	// Re-subscribe on the same connection with bit 8: on.
	if err := v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1 | subscribeWakeWordAudio}); err != nil {
		t.Fatal(err)
	}
	if !v.turn.wakeWordAudio.Load() {
		t.Fatal("wake word audio did not turn on with flag 8")
	}

	// Re-subscribe on the same connection without bit 8: off.
	if err := v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1}); err != nil {
		t.Fatal(err)
	}
	if v.turn.wakeWordAudio.Load() {
		t.Fatal("wake word audio stayed on after re-subscribe without flag 8")
	}

	// Turn back on, then unsubscribe: off.
	_ = v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1 | subscribeWakeWordAudio})
	_ = v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: false, Flags: 1 | subscribeWakeWordAudio})
	if v.turn.wakeWordAudio.Load() {
		t.Fatal("wake word audio stayed on after subscribe=false")
	}

	// Turn back on, then close the connection: off.
	_ = v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1 | subscribeWakeWordAudio})
	v.ConnClosed(c1)
	if v.turn.wakeWordAudio.Load() {
		t.Fatal("wake word audio stayed on after ConnClosed")
	}

	// A newer connection takes over; the older connection unsubscribing or closing must not clear it.
	_ = v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1 | subscribeWakeWordAudio})
	_ = v.Handle(ctx, c2, &api.SubscribeVoiceAssistantRequest{Subscribe: true, Flags: 1 | subscribeWakeWordAudio})
	_ = v.Handle(ctx, c1, &api.SubscribeVoiceAssistantRequest{Subscribe: false})
	if !v.turn.wakeWordAudio.Load() {
		t.Fatal("older connection's subscribe=false clobbered newer connection")
	}
	v.ConnClosed(c1)
	if !v.turn.wakeWordAudio.Load() {
		t.Fatal("older connection's ConnClosed clobbered newer connection")
	}
	v.ConnClosed(c2)
	if v.turn.wakeWordAudio.Load() {
		t.Fatal("active connection's ConnClosed did not clear wake word audio")
	}
}

// wakeRig runs conversation turns with a controllable clock, fake microphone history/live frames,
// and captured Home Assistant requests and audio bytes.
type wakeRig struct {
	*conversation
	t           *testing.T
	at          time.Time
	mu          sync.Mutex
	wakeStarts  []wakeStart
	plainStarts []string
	watches     []string
	order       []string
	data        []byte
	data2       []byte
	maxMsg      int
	twice       int
	stops       int
	busyMic     bool
	ring        []int16
	live        [][]int16
	waited      time.Duration // how long the start waited for the word's tail
}

// tailTag marks what the microphones heard while a start waited for the word's tail.
const tailTag = 500

func newWakeRig(t *testing.T, client string) *wakeRig {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	wasChime := wakeChime
	wakeChime = func(int, bool) {}
	t.Cleanup(func() { wakeChime = wasChime })

	wasClient := haClient
	haClient = func(*conversation) string { return client }
	t.Cleanup(func() { haClient = wasClient })

	r := &wakeRig{t: t, at: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	// The wait for the word's tail passes on the rig's clock, and the microphones hear it meanwhile:
	// samples tagged tailTag, after the ring the test set.
	wasWait := waitWakeTail
	waitWakeTail = func(d time.Duration) {
		r.mu.Lock()
		r.at = r.at.Add(d)
		r.ring = append(r.ring, filledSamples(samplesIn(d), tailTag)...)
		r.waited += d
		r.mu.Unlock()
	}
	t.Cleanup(func() { waitWakeTail = wasWait })
	c := newConversation(&esphome.VoiceSatellite{ActiveWakeWords: []string{"okay_nabu", "hey_jarvis"}})
	c.source = mic.New()
	c.claim = c.leds.Claim(led.PriorityTurn)
	c.out = make(chan func() error, 4096)
	c.now = func() time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.at
	}
	c.busy = func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.busyMic
	}
	c.ha.ready = func() bool { return true }
	c.ha.finished = func(bool) error { return nil }
	c.ha.stop = func() error {
		r.mu.Lock()
		r.stops++
		r.mu.Unlock()
		return nil
	}
	c.ha.start = func(phrase string) error {
		r.mu.Lock()
		r.plainStarts = append(r.plainStarts, phrase)
		r.order = append(r.order, "start")
		r.mu.Unlock()
		return nil
	}
	c.ha.startWake = func(w wakeStart) error {
		r.mu.Lock()
		r.wakeStarts = append(r.wakeStarts, w)
		r.order = append(r.order, "startWake")
		r.mu.Unlock()
		return nil
	}
	c.ha.watch = func(phrase string) error {
		r.mu.Lock()
		r.watches = append(r.watches, phrase)
		r.mu.Unlock()
		return nil
	}
	c.ha.send = func(d, d2 []byte) error {
		r.mu.Lock()
		r.data = append(r.data, d...)
		r.data2 = append(r.data2, d2...)
		r.maxMsg = max(r.maxMsg, len(d)+len(d2))
		if d2 != nil {
			r.twice++
		}
		r.order = append(r.order, "audio")
		r.mu.Unlock()
		return nil
	}
	c.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
		want := int(d/time.Millisecond) * mic.Rate / 1000
		r.mu.Lock()
		have := len(r.ring)
		take := min(want, have)
		var pre []int16
		if take > 0 {
			pre = append([]int16(nil), r.ring[have-take:]...)
		}
		ch := make(chan []int16, len(r.live))
		for _, f := range r.live {
			ch <- f
		}
		close(ch)
		r.mu.Unlock()
		return ch, pre, func() {}
	}
	c.buffered = func() int {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.ring)
	}
	r.conversation = c
	t.Cleanup(func() {
		c.handle(event{kind: evCancel})
		c.dropWatch()
		c.claim.Release()
		streams.Wait()
	})
	return r
}

func (r *wakeRig) drain() {
	streams.Wait()
	for {
		select {
		case fn := <-r.out:
			_ = fn()
		default:
			return
		}
	}
}

func filledSamples(n int, v int16) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func taggedFrames(count int, v int16) [][]int16 {
	out := make([][]int16, count)
	for i := range out {
		out[i] = filledSamples(mic.FrameSamples, v)
	}
	return out
}

// Wake audio byte counts are exact on one channel and two channels, including when the ring holds
// less than two seconds, and StartWake is always queued ahead of the first audio chunk.
func TestWakeAudioExactByteCounts(t *testing.T) {
	t.Run("single channel full ring", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.5.3")
		r.wakeWordAudio.Store(true)
		r.ring = append(filledSamples(mic.Rate, 100), filledSamples(2*mic.Rate, 200)...)
		r.live = taggedFrames(2, 400)
		r.wakeCrossed(0, 0.91, 0.85, r.at, time.Time{})

		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 1 || len(r.plainStarts) != 0 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 1 and 0", len(r.wakeStarts), len(r.plainStarts))
		}
		w := r.wakeStarts[0]
		// The 2 s up to the detection and the word's tail, heard while the start waited for it.
		wantWakeBytes := uint32((2*mic.Rate + samplesIn(wakeAudioTail)) * 2)
		if r.waited != wakeAudioTail {
			t.Fatalf("waited %v for the word's tail, want %v", r.waited, wakeAudioTail)
		}
		wantPhrase, _ := r.phraseFor(0)
		if w.id != "okay_nabu" || w.phrase != wantPhrase || w.audioBytes != wantWakeBytes || w.audioBytes2 != 0 ||
			w.probability != float32(0.91) || w.cutoff != float32(0.85) {
			t.Fatalf("wakeStart = %+v", w)
		}
		if r.twice != 0 || len(r.data2) != 0 {
			t.Fatalf("unexpected second channel: twice=%d len=%d", r.twice, len(r.data2))
		}
		want := append(pcm(append(filledSamples(2*mic.Rate, 200), filledSamples(samplesIn(wakeAudioTail), tailTag)...)), pcm(filledSamples(2*mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data, want) {
			t.Fatalf("sent %d bytes, want %d matching wake + live", len(r.data), len(want))
		}
		if len(r.order) < 2 || r.order[0] != "startWake" || r.order[1] != "audio" {
			t.Fatalf("wire order = %v, want startWake before audio", r.order)
		}
	})

	t.Run("dual channel full ring", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		r.ring = append(filledSamples(mic.Rate, 100), filledSamples(2*mic.Rate, 200)...)
		r.live = taggedFrames(2, 400)
		r.wakeCrossed(0, 0.93, 0.85, r.at, time.Time{})

		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 1 {
			t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
		}
		w := r.wakeStarts[0]
		wantWakeBytes := uint32((2*mic.Rate + samplesIn(wakeAudioTail)) * 2)
		if w.audioBytes != wantWakeBytes || w.audioBytes2 != wantWakeBytes {
			t.Fatalf("bytes=(%d, %d), want (%d, %d)", w.audioBytes, w.audioBytes2, wantWakeBytes, wantWakeBytes)
		}
		if len(r.data) != len(r.data2) {
			t.Fatalf("channel lengths differ: ch0=%d ch1=%d", len(r.data), len(r.data2))
		}
		want := append(pcm(append(filledSamples(2*mic.Rate, 200), filledSamples(samplesIn(wakeAudioTail), tailTag)...)), pcm(filledSamples(2*mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data2, want) {
			t.Fatalf("channel 1 bytes = %d, want %d matching wake + live", len(r.data2), len(want))
		}
		if r.maxMsg >= 65515 {
			t.Fatalf("audio message size %d reached Noise frame limit", r.maxMsg)
		}
	})

	t.Run("dual channel part-full ring", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		partSamples := 1500 * mic.Rate / 1000
		r.ring = filledSamples(partSamples, 250)
		r.live = taggedFrames(2, 400)
		r.wakeCrossed(0, 0.89, 0.85, r.at, time.Time{})

		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 1 {
			t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
		}
		wantWakeBytes := uint32((partSamples + samplesIn(wakeAudioTail)) * 2)
		w := r.wakeStarts[0]
		if w.audioBytes != wantWakeBytes || w.audioBytes2 != wantWakeBytes {
			t.Fatalf("part-full bytes=(%d, %d), want (%d, %d)", w.audioBytes, w.audioBytes2, wantWakeBytes, wantWakeBytes)
		}
		if len(r.data) != len(r.data2) {
			t.Fatalf("channel lengths differ: ch0=%d ch1=%d", len(r.data), len(r.data2))
		}
		// r.ring holds the word's tail too by now.
		want := append(pcm(r.ring), pcm(filledSamples(2*mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data2, want) {
			t.Fatalf("channel 1 bytes = %d, want %d", len(r.data2), len(want))
		}
	})

	t.Run("part-full ring below minimum sends plain start", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		histSamples := int(mic.History/time.Millisecond) * mic.Rate / 1000
		partSamples := 600 * mic.Rate / 1000
		r.ring = append(filledSamples(partSamples-histSamples, 100), filledSamples(histSamples, 250)...)
		r.live = taggedFrames(2, 400)
		var unlistens int
		baseListen := r.listen
		r.listen = func(name string, d time.Duration) (<-chan []int16, []int16, func()) {
			ch, pre, un := baseListen(name, d)
			return ch, pre, func() {
				r.mu.Lock()
				unlistens++
				r.mu.Unlock()
				un()
			}
		}
		r.wakeCrossed(0, 0.89, 0.85, r.at, time.Time{})

		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("sub-second ring: wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
		// The start waited for the word's tail before it found too little history: r.ring holds it.
		want := append(pcm(r.ring[len(r.ring)-histSamples:]), pcm(filledSamples(2*mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data2, want) {
			t.Fatalf("streamed %d bytes, want %d (plain history + live, no sub-second wake prefix)", len(r.data2), len(want))
		}
		if unlistens != 2 {
			t.Fatalf("unlistens = %d, want 2 (discarded pre-opened listener plus plain stream)", unlistens)
		}
	})

	t.Run("delayed start with sub-minimum wake part sends plain start", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		delay := 350 * time.Millisecond
		delaySamples := int(delay/time.Millisecond) * mic.Rate / 1000
		wakePart := filledSamples(850*mic.Rate/1000, 100)
		cmdPart := filledSamples(delaySamples, 300)
		r.ring = append(wakePart, cmdPart...)
		r.live = taggedFrames(1, 400)

		detectedAt := r.at.Add(-delay)
		r.wakeCrossed(0, 0.90, 0.85, detectedAt, time.Time{})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: detectedAt, waited: delay})
		r.drain()

		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("delayed sub-minimum ring: wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})

	t.Run("second slot sends its model id and crossing", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		if err := config.Set().Wake(1).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		r.wakeWordAudio.Store(true)
		r.ring = filledSamples(2*mic.Rate, 200)
		r.live = taggedFrames(1, 400)
		r.wakeCrossed(1, 0.94, 0.80, r.at, time.Time{})

		r.handle(event{kind: evStart, slot: 1, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 1 {
			t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
		}
		w := r.wakeStarts[0]
		wantWakeBytes := uint32((2*mic.Rate + samplesIn(wakeAudioTail)) * 2)
		if w.id != "hey_jarvis" || w.audioBytes != wantWakeBytes || w.audioBytes2 != wantWakeBytes ||
			w.probability != float32(0.94) || w.cutoff != float32(0.80) {
			t.Fatalf("slot 1 wakeStart = %+v", w)
		}
	})

	t.Run("empty ring sends plain start", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		r.live = taggedFrames(1, 400)

		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("empty ring: wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})
}

// When Nearest or a command-word contest delays turn start by 350 ms after detection, wake audio
// ends at n.at and the 350 ms spoken after detection follows immediately after byte
// wake_word_audio_bytes.
func TestWakeAudioDelayedStart(t *testing.T) {
	r := newWakeRig(t, "Home Assistant 2026.12.1")
	r.wakeWordAudio.Store(true)

	delay := 350 * time.Millisecond
	delaySamples := int(delay/time.Millisecond) * mic.Rate / 1000
	wakePart := filledSamples(2*mic.Rate, 200)
	cmdPart := filledSamples(delaySamples, 300)
	r.ring = append(filledSamples(mic.Rate/2, 100), append(wakePart, cmdPart...)...)
	r.live = taggedFrames(2, 400)

	detectedAt := r.at.Add(-delay)
	r.wakeCrossed(0, 0.92, 0.85, detectedAt, time.Time{})
	r.handle(event{kind: evStart, slot: 0, woke: true, at: detectedAt, waited: delay})
	r.drain()

	if len(r.wakeStarts) != 1 {
		t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
	}
	w := r.wakeStarts[0]
	// Started 350 ms after the detection: nothing to wait for, and the first 300 ms of what followed
	// it are the word's tail.
	if r.waited != 0 {
		t.Fatalf("waited %v, want none", r.waited)
	}
	tailN := samplesIn(wakeAudioTail)
	wantWakeBytes := uint32((len(wakePart) + tailN) * 2)
	if w.audioBytes != wantWakeBytes || w.audioBytes2 != wantWakeBytes {
		t.Fatalf("bytes=(%d, %d), want (%d, %d)", w.audioBytes, w.audioBytes2, wantWakeBytes, wantWakeBytes)
	}
	if !bytes.Equal(r.data2[:wantWakeBytes], pcm(append(append([]int16(nil), wakePart...), cmdPart[:tailN]...))) {
		t.Fatal("bytes before wake_word_audio_bytes were not the 2 s to n.at and the 300 ms after it")
	}
	cmdEnd := len(wakePart)*2 + len(cmdPart)*2
	if !bytes.Equal(r.data2[wantWakeBytes:cmdEnd], pcm(cmdPart[tailN:])) {
		t.Fatal("the rest of the 350 ms after detection did not follow wake_word_audio_bytes")
	}
	if !bytes.Equal(r.data2[cmdEnd:], pcm(filledSamples(2*mic.FrameSamples, 400))) {
		t.Fatal("live frames did not follow the post-detection history")
	}
}

// busyAt clamps wake word audio (with a watchTick margin, because busyAt is only refreshed on the
// evWatch tick) so audio from a call, camera talkback, or mute is never sent, even when Confirm
// wake with Home Assistant is off. When the clamp leaves less than wakeAudioMin, the turn falls
// back to a plain start with no wake fields and no wake prefix.
func TestWakeAudioBusyAtClamp(t *testing.T) {
	t.Run("clamps above minimum after watch tick margin", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		r.ring = append(filledSamples(2*mic.Rate, 100), filledSamples(1500*mic.Rate/1000, 200)...)
		r.live = taggedFrames(1, 400)

		// Mark the microphones busy at r.at via evWatch; Confirm is off, wakeWordAudio is on.
		r.busyMic = true
		r.handle(event{kind: evWatch})
		if !r.busyAt.Equal(r.at) {
			t.Fatalf("busyAt = %v, want %v", r.busyAt, r.at)
		}
		r.busyMic = false

		// watchTick + 1500 ms later: subtracting the watchTick margin clamps wake audio to 1500 ms.
		r.at = r.at.Add(watchTick + 1500*time.Millisecond)
		r.wakeCrossed(0, 0.90, 0.85, r.at, time.Time{})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 1 {
			t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
		}
		wantBytes := uint32((1500*mic.Rate/1000 + samplesIn(wakeAudioTail)) * 2)
		if r.wakeStarts[0].audioBytes != wantBytes || r.wakeStarts[0].audioBytes2 != wantBytes {
			t.Fatalf("clamped bytes = (%d, %d), want (%d, %d)", r.wakeStarts[0].audioBytes, r.wakeStarts[0].audioBytes2, wantBytes, wantBytes)
		}
		if !bytes.Equal(r.data2[:wantBytes], pcm(append(filledSamples(1500*mic.Rate/1000, 200), filledSamples(samplesIn(wakeAudioTail), tailTag)...))) {
			t.Fatal("clamped wake audio reached back past busyAt plus watchTick")
		}
	})

	t.Run("watch tick margin drops below minimum", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		histSamples := int(mic.History/time.Millisecond) * mic.Rate / 1000
		r.ring = append(filledSamples(2*mic.Rate, 100), filledSamples(histSamples, 200)...)
		r.live = taggedFrames(1, 400)

		r.busyMic = true
		r.handle(event{kind: evWatch})
		r.busyMic = false

		// 1500 ms after busyAt leaves only 500 ms after the watchTick margin, below wakeAudioMin:
		// fall back to a plain start so wake audio never reaches into the last second of a call or mute.
		r.at = r.at.Add(1500 * time.Millisecond)
		r.wakeCrossed(0, 0.90, 0.85, r.at, time.Time{})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
		wantPhrase, _ := r.phraseFor(0)
		if r.plainStarts[0] != wantPhrase {
			t.Fatalf("plain start phrase = %q, want %q", r.plainStarts[0], wantPhrase)
		}
		want := append(pcm(filledSamples(histSamples, 200)), pcm(filledSamples(mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data2, want) {
			t.Fatalf("streamed %d bytes, want %d (plain history + live, no wake prefix)", len(r.data2), len(want))
		}
	})

	t.Run("within watch tick sends plain start", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		histSamples := int(mic.History/time.Millisecond) * mic.Rate / 1000
		r.ring = append(filledSamples(2*mic.Rate, 100), filledSamples(histSamples, 200)...)
		r.live = taggedFrames(1, 400)

		r.busyMic = true
		r.handle(event{kind: evWatch})
		r.busyMic = false

		// 300 ms later is inside watchTick: fall back to a plain start with no wake prefix.
		r.at = r.at.Add(300 * time.Millisecond)
		r.wakeCrossed(0, 0.90, 0.85, r.at, time.Time{})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()

		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
		wantPhrase, _ := r.phraseFor(0)
		if r.plainStarts[0] != wantPhrase {
			t.Fatalf("plain start phrase = %q, want %q", r.plainStarts[0], wantPhrase)
		}
		want := append(pcm(filledSamples(histSamples, 200)), pcm(filledSamples(mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data2, want) {
			t.Fatalf("streamed %d bytes, want %d (plain history + live, no wake prefix)", len(r.data2), len(want))
		}
	})
}

// With a wake tone on and echo cancellation off (holdsForTone), the pre-detection wake audio is
// kept intact while only the chime portion is held back: at the time Voice Support accepts for a
// held wake sound (#954), or around detection for an early chime (#727).
func TestWakeAudioToneHoldKeepsWakePre(t *testing.T) {
	t.Run("chime held until Voice Support accepts", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.5.3")
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(false); err != nil {
			t.Fatal(err)
		}
		if !holdsForTone(0, false) {
			t.Fatal("expected holdsForTone to be true")
		}
		r.wakeWordAudio.Store(true)

		var chimeMu sync.Mutex
		chimes := 0
		wakeChime = func(int, bool) {
			chimeMu.Lock()
			chimes++
			chimeMu.Unlock()
		}

		// Control clock() so the test deterministically observes the during-chime frame held back
		// and the post-chime frame sent once toneEnds elapses.
		var clockMu sync.Mutex
		fakeNow := r.at
		clockCalls := 0
		frameHeld := make(chan struct{})
		wasClock := clock
		clock = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			clockCalls++
			if clockCalls == 2 {
				close(frameHeld)
			}
			return fakeNow
		}
		t.Cleanup(func() { clock = wasClock })

		delay := 350 * time.Millisecond
		delaySamples := int(delay/time.Millisecond) * mic.Rate / 1000
		wakePart := filledSamples(2*mic.Rate, 200)
		postPart := filledSamples(delaySamples, 300)
		r.ring = append(wakePart, postPart...)

		liveCh := make(chan []int16)
		r.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
			want := int(d/time.Millisecond) * mic.Rate / 1000
			r.mu.Lock()
			take := min(want, len(r.ring))
			pre := append([]int16(nil), r.ring[len(r.ring)-take:]...)
			r.mu.Unlock()
			return liveCh, pre, func() {}
		}

		detectedAt := r.at.Add(-delay)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: detectedAt, waited: delay})

		// Before Voice Support accepts, the chime is held, so wakePre, cmdPre, and pre-verdict live
		// frames all stream without being held back.
		preVerdict := filledSamples(mic.FrameSamples, 400)
		liveCh <- preVerdict
		wantPreVerdict := append(pcm(wakePart), pcm(postPart)...)
		wantPreVerdict = append(wantPreVerdict, pcm(preVerdict)...)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			for len(r.out) > 0 {
				_ = (<-r.out)()
			}
			r.mu.Lock()
			n := len(r.data)
			r.mu.Unlock()
			if n >= len(wantPreVerdict) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		r.mu.Lock()
		gotBefore := append([]byte(nil), r.data...)
		r.mu.Unlock()
		if !bytes.Equal(gotBefore, wantPreVerdict) {
			t.Fatalf("sent %d bytes before verdict, want %d (wakePre + cmdPre + pre-verdict live)", len(gotBefore), len(wantPreVerdict))
		}
		chimeMu.Lock()
		gotChimes := chimes
		chimeMu.Unlock()
		if gotChimes != 0 {
			t.Fatalf("chimes before verdict = %d, want 0", gotChimes)
		}

		// Voice Support accepts and the run moves on to STT: chime plays now, arming tone hold for toneEnds.
		r.handle(event{kind: evSTTStart})
		duringChime := filledSamples(mic.FrameSamples, 450)
		liveCh <- duringChime
		select {
		case <-frameHeld:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pump to hold during-chime frame")
		}

		// Advance past toneEnds: live audio resumes.
		clockMu.Lock()
		fakeNow = fakeNow.Add(toneEnds(0, false) + time.Millisecond)
		clockMu.Unlock()
		afterChime := filledSamples(mic.FrameSamples, 500)
		liveCh <- afterChime
		close(liveCh)
		r.drain()

		if len(r.wakeStarts) != 1 {
			t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
		}
		// The word's tail, the first 300 ms after the detection, is wake audio; the chime plays later.
		tailN := samplesIn(wakeAudioTail)
		wantBytes := uint32((len(wakePart) + tailN) * 2)
		if r.wakeStarts[0].audioBytes != wantBytes {
			t.Fatalf("audioBytes=%d, want %d", r.wakeStarts[0].audioBytes, wantBytes)
		}
		wantFinal := append(wantPreVerdict, pcm(afterChime)...)
		if !bytes.Equal(r.data, wantFinal) {
			t.Fatalf("sent %d bytes, want %d (during-chime frame held back, pre-verdict and post-chime sent)", len(r.data), len(wantFinal))
		}
	})

	t.Run("early chime played at detection", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.5.3")
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(false); err != nil {
			t.Fatal(err)
		}
		r.wakeWordAudio.Store(true)

		toneLen := toneEnds(0, false)
		latency := speaker.Get().Latency()
		// Place detection and early chime far enough before start that the chime ended 100 ms ago.
		queued := (toneLen + latency + captureLag + 100*time.Millisecond).Truncate(time.Millisecond)
		queuedSamples := int(queued/time.Millisecond) * mic.Rate / 1000
		ago := chimedAgo(queued, latency)
		cmdIn := queuedSamples - samplesIn(ago) + samplesIn(toneLen)
		postChimeSamples := queuedSamples - cmdIn
		if cmdIn <= 0 || postChimeSamples <= 0 {
			t.Fatalf("bad test geometry: queued=%v cmdIn=%d postChime=%d", queued, cmdIn, postChimeSamples)
		}

		wakePart := filledSamples(2*mic.Rate, 200)
		chimePart := filledSamples(cmdIn, 300)
		afterChimePart := filledSamples(postChimeSamples, 350)
		r.ring = append(wakePart, append(chimePart, afterChimePart...)...)
		r.live = taggedFrames(1, 400)

		detectedAt := r.at.Add(-queued)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: detectedAt, waited: queued, chimed: detectedAt})
		r.drain()

		if len(r.wakeStarts) != 1 {
			t.Fatalf("wakeStarts=%d, want 1", len(r.wakeStarts))
		}
		// A chime played at the word with no echo canceller: no tail, or the chime would be in it.
		wantWakeBytes := uint32(len(wakePart) * 2)
		if r.wakeStarts[0].audioBytes != wantWakeBytes {
			t.Fatalf("audioBytes=%d, want %d", r.wakeStarts[0].audioBytes, wantWakeBytes)
		}
		want := append(pcm(wakePart), pcm(afterChimePart)...)
		want = append(want, pcm(filledSamples(mic.FrameSamples, 400))...)
		if !bytes.Equal(r.data, want) {
			t.Fatalf("sent %d bytes, want %d (wakePre + post-chime cmdPre + live, chime dropped)", len(r.data), len(want))
		}
	})
}

// Non-local-wake turns and non-HA backends never send wake word audio fields even when HA subscribed
// with flag 8.
func TestExcludedTurnsSendNoWakeAudio(t *testing.T) {
	setup := func(t *testing.T) *wakeRig {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)
		r.ring = filledSamples(2*mic.Rate, 200)
		r.live = taggedFrames(1, 400)
		r.wakeCrossed(0, 0.95, 0.85, r.at, time.Time{})
		return r
	}

	t.Run("button start", func(t *testing.T) {
		r := setup(t)
		r.handle(event{kind: evStart, slot: 0, woke: false, at: r.at})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})

	t.Run("follow up", func(t *testing.T) {
		r := setup(t)
		r.start(nextTurn{slot: 0, followUp: true, at: r.at})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})

	t.Run("HA start_conversation", func(t *testing.T) {
		r := setup(t)
		r.handle(event{kind: evStart, slot: 0, asked: true, at: r.at})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})

	t.Run("afterWatch", func(t *testing.T) {
		r := setup(t)
		r.start(nextTurn{slot: 0, woke: true, afterWatch: true, at: r.at})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})

	t.Run("watchStream and continued", func(t *testing.T) {
		r := setup(t)
		if err := config.Set().OnHA().Stream(true); err != nil {
			t.Fatal(err)
		}
		r.handle(event{kind: evWatch})
		r.handle(event{kind: evWakeStart})
		r.handle(event{kind: evWakeEnd})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.watches) != 1 {
			t.Fatalf("wakeStarts=%d watches=%d, want 0 and 1", len(r.wakeStarts), len(r.watches))
		}
	})

	t.Run("watchConfirm and continued", func(t *testing.T) {
		r := setup(t)
		if err := config.Set().OnHA().Confirm(true); err != nil {
			t.Fatal(err)
		}
		r.handle(event{kind: evCandidate, slot: 0, peak: 0.78})
		r.handle(event{kind: evWakeEnd})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.watches) != 1 {
			t.Fatalf("wakeStarts=%d watches=%d, want 0 and 1", len(r.wakeStarts), len(r.watches))
		}
	})

	t.Run("announcement with start_conversation", func(t *testing.T) {
		r := setup(t)
		url, release := heldSpeech(t)
		close(release)
		r.announce(esphome.Announce{MediaID: url, Text: "Anything else?", StartConversation: true})
		r.handle(next(t, r.conversation, evStart))
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})

	t.Run("direct backend", func(t *testing.T) {
		r := setup(t)
		if err := config.Set().Brain().Set(config.Brain{
			Mode: config.BrainDirect,
			STT:  "198.51.100.1:10300",
			TTS:  "198.51.100.1:10200",
			LLM:  "http://198.51.100.1:8080/v1",
		}); err != nil {
			t.Fatal(err)
		}
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		_ = r.direct.Stop()
		if len(r.wakeStarts) != 0 || r.be != r.direct {
			t.Fatalf("wakeStarts=%d backend=%T, want 0 and *direct", len(r.wakeStarts), r.be)
		}
	})

	t.Run("realtime backend", func(t *testing.T) {
		r := setup(t)
		if err := config.Set().Wake(0).Realtime(true); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Realtime().Set("openai", "", "", "", 0); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Realtime().SetKey("sk-test"); err != nil {
			t.Fatal(err)
		}
		r.realtime.dial = func(context.Context, realtime.Config) (rtSession, error) {
			return nil, errors.New("not dialed in test")
		}
		t.Cleanup(func() { _ = r.realtime.Stop(); r.realtime.counting.Wait() })
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		streams.Wait()
		if len(r.wakeStarts) != 0 || r.be != r.realtime {
			t.Fatalf("wakeStarts=%d backend=%T, want 0 and *rtBackend", len(r.wakeStarts), r.be)
		}
	})

	t.Run("wake word audio off", func(t *testing.T) {
		r := setup(t)
		r.wakeWordAudio.Store(false)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
	})
}

func hasSpokeEnd(ch chan event) bool {
	for {
		select {
		case e := <-ch:
			if e.kind == evSpokeEnd {
				return true
			}
		default:
			return false
		}
	}
}

// Loud speech inside wakePre never counts as command speech for endpoint.Detector or arms saidCheck,
// with a wake tone off or on.
func TestWakeAudioDoesNotTriggerEndpointOrSaidCheck(t *testing.T) {
	wakeSpeech, _ := voiced(2.0, -12)
	_, cmdSpeech := voiced(0.5, -12)
	quietFrames := taggedFrames(100, 0) // 2.0 s of silence (20 windows)

	t.Run("tone off", func(t *testing.T) {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().DeviceEnds(true); err != nil {
			t.Fatal(err)
		}

		// Wake speech alone followed by 2 s of silence must not fire evSpokeEnd.
		c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in := make(chan []int16, len(quietFrames))
		for _, f := range quietFrames {
			in <- f
		}
		close(in)
		c.pumpWake(context.Background(), (&channels{}).backend(), 0, false, false, false, "turn1", -1, 0,
			wakeSpeech, len(wakeSpeech), nil, true, in)
		if hasSpokeEnd(c.events) {
			t.Fatal("end-of-speech fired on wake word audio alone with tone off")
		}

		// Real command speech after the wake audio followed by silence does fire evSpokeEnd.
		c2 := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in2 := make(chan []int16, len(cmdSpeech)+len(quietFrames))
		for _, f := range cmdSpeech {
			in2 <- f
		}
		for _, f := range quietFrames {
			in2 <- f
		}
		close(in2)
		c2.pumpWake(context.Background(), (&channels{}).backend(), 0, false, false, false, "turn2", -1, 0,
			wakeSpeech, len(wakeSpeech), nil, true, in2)
		if !hasSpokeEnd(c2.events) {
			t.Fatal("end-of-speech did not fire after real command speech ended")
		}
	})

	t.Run("tone on with AEC does not arm saidCheck", func(t *testing.T) {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().Cancel(true); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Microphone().DeviceEnds(true); err != nil {
			t.Fatal(err)
		}

		// First two clock reads stay inside the tone (computing deafUntil and see(cmdPre)); live
		// frames see the clock past deafUntil, triggering heardOut().
		t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
		calls := 0
		wasClock := clock
		clock = func() time.Time {
			calls++
			if calls <= 2 {
				return t0
			}
			return t0.Add(time.Minute)
		}
		t.Cleanup(func() { clock = wasClock })

		// 3.6 s of silence (36 windows > saidQuiet=30) would trigger saidCheck if wakePre had armed it.
		longQuiet := taggedFrames(180, 0)
		c := &conversation{source: mic.New(), out: make(chan func() error, 4096), events: make(chan event, 64)}
		in := make(chan []int16, len(longQuiet))
		for _, f := range longQuiet {
			in <- f
		}
		close(in)
		c.pumpWake(context.Background(), (&channels{}).backend(), 0, false, false, false, "turn3", -1, 0,
			wakeSpeech, len(wakeSpeech), nil, true, in)
		if hasSpokeEnd(c.events) {
			t.Fatal("saidCheck or end-of-speech fired on wake word audio alone with tone on")
		}
	})
}

// Turn recordings keep only the post-wake history and live frames, never the pre-detection wake
// word audio.
func TestTurnRecordingExcludesWakeAudio(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recordings")
	oldDir := layout.RecordingDir
	layout.RecordingDir = dir
	t.Cleanup(func() { layout.RecordingDir = oldDir })

	r := newWakeRig(t, "Home Assistant 2026.12.1")
	if err := config.Set().Wake(0).Recordings(1); err != nil {
		t.Fatal(err)
	}
	r.wakeWordAudio.Store(true)

	delay := 350 * time.Millisecond
	delaySamples := int(delay/time.Millisecond) * mic.Rate / 1000
	wakePart := filledSamples(2*mic.Rate, 200)
	cmdPart := filledSamples(delaySamples, 300)
	r.ring = append(wakePart, cmdPart...)
	r.live = taggedFrames(2, 400)

	detectedAt := r.at.Add(-delay)
	r.handle(event{kind: evStart, slot: 0, woke: true, at: detectedAt, waited: delay})
	id := r.turn.ID()
	r.drain()
	r.handle(event{kind: evCancel})

	raw, err := os.ReadFile(filepath.Join(dir, id+".wav"))
	if err != nil {
		t.Fatalf("reading saved recording: %v", err)
	}
	const wavHeader = 44
	if len(raw) < wavHeader {
		t.Fatalf("recording too short: %d bytes", len(raw))
	}
	// The word's tail, the first 300 ms after the detection, is wake audio too.
	want := append(pcm(cmdPart[samplesIn(wakeAudioTail):]), pcm(filledSamples(2*mic.FrameSamples, 400))...)
	if !bytes.Equal(raw[wavHeader:], want) {
		t.Fatalf("recording has %d PCM bytes, want %d (post-wake history + live only)", len(raw)-wavHeader, len(want))
	}
}

// After VOICE_ASSISTANT_WAKE_WORD_REJECTED (13) ends an HA turn quietly, the conversation drains
// until the rejected run's RUN_END (or drainFor), so an immediate new wake survives the old
// RUN_END rather than being closed by it.
func TestWakeRejectionDrainsBeforeNewWake(t *testing.T) {
	for _, tc := range []struct {
		name  string
		think bool
	}{
		{name: "while listening"},
		{name: "while thinking", think: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newWakeRig(t, "Home Assistant 2026.12.1")
			r.wakeWordAudio.Store(true)
			r.ring = filledSamples(2*mic.Rate, 200)

			var mistakes []Mistake
			t.Cleanup(Mistaken.Listen(func(m Mistake) { mistakes = append(mistakes, m) }))

			r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
			if tc.think {
				r.think()
			}
			r.pipeline(esphome.PipelineEvent{Type: eventWakeWordRejected})
			r.handle(next(t, r.conversation, evWakeRejected))

			if r.phase != phaseIdle || !r.draining || r.grace == nil {
				t.Fatalf("after rejection: phase=%s draining=%v grace=%v", r.phase, r.draining, r.grace != nil)
			}
			if len(mistakes) != 1 {
				t.Fatalf("mistakes emitted = %d, want 1", len(mistakes))
			}

			// Immediate retry wake waits for the rejected run's RUN_END.
			r.mu.Lock()
			retryAt := r.at.Add(50 * time.Millisecond)
			r.at = retryAt
			r.mu.Unlock()
			r.handle(event{kind: evStart, slot: 0, woke: true, at: retryAt})
			if r.phase != phaseIdle || r.pending == nil {
				t.Fatalf("retry before RUN_END: phase=%s pending=%v, want idle and pending", r.phase, r.pending != nil)
			}

			// The old run's RUN_END opens the retry turn instead of closing it.
			r.handle(event{kind: evRunEnd})
			if r.phase != phaseListening || r.pending != nil || r.draining {
				t.Fatalf("after old RUN_END: phase=%s pending=%v draining=%v", r.phase, r.pending != nil, r.draining)
			}
			r.drain()
		})
	}

	t.Run("drainFor holds past graceStart and opens retry when RUN_END never arrives", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.ring = filledSamples(2*mic.Rate, 200)

		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.handle(event{kind: evWakeRejected})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		if r.phase != phaseIdle || r.pending == nil {
			t.Fatalf("retry before drainFor: phase=%s pending=%v", r.phase, r.pending != nil)
		}
		select {
		case <-r.grace.C:
			t.Fatal("rejection drain timer fired at graceStart, want drainFor")
		case <-time.After(graceStart + 150*time.Millisecond):
		}
		r.handle(event{kind: evPending})
		if r.phase != phaseListening || r.pending != nil || r.draining {
			t.Fatalf("after drainFor: phase=%s pending=%v draining=%v", r.phase, r.pending != nil, r.draining)
		}
		r.drain()
	})
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// When a full send queue prevents any piece of the pre-detection wake word audio from being queued,
// the turn ends quietly (stopping the run with one Warn line and no error state) instead of
// streaming misaligned audio; a drop after wake_word_audio_bytes behaves as before.
func TestWakeAudioDropInFullQueue(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client string
	}{
		{name: "single channel drop inside wake part", client: "Home Assistant 2026.5.3"},
		{name: "dual channel drop inside wake part", client: "Home Assistant 2026.12.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs lockedBuffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			r := newWakeRig(t, tc.client)
			r.wakeWordAudio.Store(true)
			// Room for StartWake and one piece of the 4-piece wake part; the second piece times out.
			r.out = make(chan func() error, 2)
			r.ring = filledSamples(2*mic.Rate, 200)
			r.live = taggedFrames(2, 400)

			r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
			dropEv := next(t, r.conversation, evWakeDropped)
			streams.Wait()

			if len(r.out) != cap(r.out) {
				t.Fatalf("queue length before drop = %d, want full (%d)", len(r.out), cap(r.out))
			}

			// Do not free r.out by hand: evWakeDropped must empty the queued audio itself so Stop
			// is queued rather than dropped.
			r.handle(dropEv)
			r.drain()

			if r.phase != phaseIdle {
				t.Fatalf("phase after wake audio drop = %s, want idle", r.phase)
			}
			if !r.draining || r.grace == nil {
				t.Fatalf("after wake audio drop: draining=%v grace=%v, want the run's RUN_END waited out", r.draining, r.grace != nil)
			}
			if r.stops != 1 {
				t.Fatalf("stops = %d, want 1", r.stops)
			}
			if r.shown.Failed != "" {
				t.Fatalf("shown.Failed = %q, want empty (quiet cancel)", r.shown.Failed)
			}
			if len(r.data) != 0 || len(r.data2) != 0 {
				t.Fatalf("sent (%d, %d) bytes after full-queue drop, want (0, 0)", len(r.data), len(r.data2))
			}
			// Only this turn's warning is counted: other features log to the same default logger while
			// the test runs (the Dot 5 build's mute latch check, every 5 s), and a count of every WARN
			// line failed whenever one of theirs landed inside the window.
			if warns := strings.Count(logs.String(), "wake word audio could not be queued"); warns != 1 {
				t.Fatalf("warn lines = %d, want 1:\n%s", warns, logs.String())
			}
		})
	}

	t.Run("drop after wake part keeps turn open", func(t *testing.T) {
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.wakeWordAudio.Store(true)

		delay := time.Second
		wakePart := filledSamples(2*mic.Rate, 200)
		cmdPart := filledSamples(mic.Rate, 300)
		r.ring = append(wakePart, cmdPart...)
		r.live = taggedFrames(1, 400)

		// Room for StartWake and all five wake pieces (2 s and the word's tail); the post-wake history
		// piece times out.
		r.out = make(chan func() error, 6)
		detectedAt := r.at.Add(-delay)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: detectedAt, waited: delay})
		streams.Wait()

		if r.phase != phaseListening {
			t.Fatalf("phase after post-wake drop = %s, want listening", r.phase)
		}
		if r.audioDropped.Load() == 0 {
			t.Fatal("expected post-wake drop to increment audioDropped")
		}
		for {
			select {
			case e := <-r.events:
				if e.kind == evWakeDropped {
					t.Fatal("drop after wake part unexpectedly posted evWakeDropped")
				}
			default:
				goto checked
			}
		}
	checked:
		r.drain()
		if r.stops != 0 {
			t.Fatalf("stops = %d, want 0", r.stops)
		}
		// Every piece overlapping the wake audio, the word's tail included, arrived: the fifth runs on
		// into the command.
		heard := pcm(append(append([]int16(nil), wakePart...), cmdPart...))
		wakeBytes := (len(wakePart) + samplesIn(wakeAudioTail)) * 2
		if len(r.data2) < wakeBytes || !bytes.Equal(r.data2, heard[:len(r.data2)]) {
			t.Fatalf("channel 1 sent %d bytes, want the first %d or more of wakePart and what followed", len(r.data2), wakeBytes)
		}
	})
}

// If Home Assistant re-subscribes without flag 8 or a new connection replaces the old one after
// start queued StartWake, startWithWake returns errWakeAudioChanged: the start closure stops the
// turn's audio pump before emptying the send queue so no history or live frames leak onto the
// current connection, and the turn ends quietly (Stopped/Canceled, waiting out drainFor, with no
// error chime or red ring).
func TestStartWithWakeRejectsChangedSubscription(t *testing.T) {
	setup := func(t *testing.T) (*Voice, *wakeRig, *esphome.Conn, *[]*api.VoiceAssistantRequest) {
		t.Helper()
		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.ha.startWake = r.startWithWake
		r.ring = filledSamples(2*mic.Rate, 200)
		r.live = taggedFrames(1, 400)

		var sent []*api.VoiceAssistantRequest
		wasSend := sendWakeRequest
		sendWakeRequest = func(_ *esphome.Conn, req *api.VoiceAssistantRequest) error {
			sent = append(sent, req)
			return nil
		}
		t.Cleanup(func() { sendWakeRequest = wasSend })

		v := &Voice{vs: r.vs, turn: r.conversation}
		c1 := new(esphome.Conn)
		if err := v.Handle(context.Background(), c1, &api.SubscribeVoiceAssistantRequest{
			Subscribe: true,
			Flags:     1 | subscribeWakeWordAudio,
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { v.ConnClosed(c1) })
		return v, r, c1, &sent
	}

	runChanged := func(t *testing.T, change func(v *Voice, c1 *esphome.Conn)) {
		t.Helper()
		v, r, c1, sent := setup(t)

		// Keep the live-frame stream open and feeding frames while StartWake runs, to prove the
		// audio pump is stopped and waited on before the send queue is emptied.
		liveCh := make(chan []int16, 4)
		stopFeed := make(chan struct{})
		feedDone := make(chan struct{})
		go func() {
			defer close(feedDone)
			frame := filledSamples(mic.FrameSamples, 400)
			for {
				select {
				case <-stopFeed:
					return
				case liveCh <- frame:
				}
			}
		}()
		t.Cleanup(func() {
			close(stopFeed)
			<-feedDone
		})
		r.listen = func(_ string, d time.Duration) (<-chan []int16, []int16, func()) {
			want := int(d/time.Millisecond) * mic.Rate / 1000
			r.mu.Lock()
			take := min(want, len(r.ring))
			pre := append([]int16(nil), r.ring[len(r.ring)-take:]...)
			r.mu.Unlock()
			return liveCh, pre, func() {}
		}

		reports := make(chan activity.Report, 4)
		t.Cleanup(activity.Finished.Listen(func(rep activity.Report) {
			select {
			case reports <- rep:
			default:
			}
		}))

		r.scored(0, 0.91, r.at)
		r.wakeCrossed(0, 0.91, 0.85, r.at, time.Time{})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		turnID := r.turn.ID()

		// Wait until the pump has queued history and live frames behind StartWake while still active.
		deadline := time.Now().Add(2 * time.Second)
		for len(r.out) < 5 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if len(r.out) < 5 {
			t.Fatalf("queued messages = %d, want StartWake plus wake audio pieces", len(r.out))
		}

		// Subscription changes after StartWake and wake audio are queued, while the pump is live.
		change(v, c1)

		sendCtx, cancelSend := context.WithCancel(context.Background())
		sendDone := make(chan struct{})
		go func() {
			defer close(sendDone)
			r.sends(sendCtx)
		}()
		t.Cleanup(func() {
			cancelSend()
			<-sendDone
		})

		var dropEv event
		waitDrop := time.After(2 * time.Second)
		for dropEv.kind != evWakeDropped {
			select {
			case e := <-r.events:
				if e.kind == evError {
					t.Fatalf("unexpected evError after subscription change: %+v", e)
				}
				if e.kind == evWakeDropped {
					dropEv = e
				}
			case <-waitDrop:
				t.Fatal("timed out waiting for evWakeDropped")
			}
		}
		// The pump must already have exited before evWakeDropped is posted, and letting sends keep
		// running briefly must not send any further audio from this turn.
		streams.Wait()
		time.Sleep(20 * time.Millisecond)
		cancelSend()
		<-sendDone

		for {
			select {
			case e := <-r.events:
				if e.kind == evError {
					t.Fatalf("unexpected evError after subscription change: %+v", e)
				}
			default:
				goto noErrors
			}
		}
	noErrors:
		if len(*sent) != 0 {
			t.Fatalf("sent %d wake start requests, want 0", len(*sent))
		}
		if len(r.data) != 0 || len(r.data2) != 0 || len(r.plainStarts) != 0 {
			t.Fatalf("leaked audio or plain start: ch0=%d ch1=%d plainStarts=%d",
				len(r.data), len(r.data2), len(r.plainStarts))
		}

		r.handle(dropEv)
		if r.phase != phaseIdle {
			t.Fatalf("phase after subscription change = %s, want idle", r.phase)
		}
		if r.draining {
			t.Fatal("after subscription change: draining, but no start went out, so no run's end is coming")
		}
		if r.shown.Failed != "" {
			t.Fatalf("shown.Failed = %q, want empty (quiet cancel)", r.shown.Failed)
		}
		if !r.quietAt.IsZero() {
			t.Fatalf("quietAt = %v, want zero (no error chime or red ring)", r.quietAt)
		}
		var rep activity.Report
		gotReport := false
		reportDeadline := time.After(2 * time.Second)
		for !gotReport {
			select {
			case cand := <-reports:
				if cand.ID == turnID {
					rep = cand
					gotReport = true
				}
			case <-reportDeadline:
				t.Fatal("timed out waiting for finished turn report")
			}
		}
		if rep.Ended != activity.Canceled || rep.Reason != activity.Stopped || rep.Error != "" {
			t.Fatalf("turn report = (ended=%q reason=%q error=%q), want (canceled, stopped, \"\")",
				rep.Ended, rep.Reason, rep.Error)
		}
	}

	t.Run("resubscribe without flag 8", func(t *testing.T) {
		runChanged(t, func(v *Voice, c1 *esphome.Conn) {
			if err := v.Handle(context.Background(), c1, &api.SubscribeVoiceAssistantRequest{
				Subscribe: true,
				Flags:     1,
			}); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("new connection replaces old", func(t *testing.T) {
		runChanged(t, func(v *Voice, _ *esphome.Conn) {
			c2 := new(esphome.Conn)
			t.Cleanup(func() { v.ConnClosed(c2) })
			if err := v.Handle(context.Background(), c2, &api.SubscribeVoiceAssistantRequest{
				Subscribe: true,
				Flags:     1 | subscribeWakeWordAudio,
			}); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("same connection with flag 8 still sends", func(t *testing.T) {
		_, r, _, sent := setup(t)
		r.wakeCrossed(0, 0.91, 0.85, r.at, time.Time{})
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		if len(*sent) != 1 {
			t.Fatalf("sent %d wake start requests, want 1", len(*sent))
		}
		if len(r.data) == 0 || len(r.data2) == 0 {
			t.Fatalf("expected audio to stream on unchanged connection: ch0=%d ch1=%d", len(r.data), len(r.data2))
		}
	})
}

// Without Voice Support (wakeBytes == 0), sendPieces handles ctx.Done the same way it handles a
// timeout: counting audioDropped, logging the unsent-history warning, and returning true. With
// wake audio (wakeBytes > 0), cancellation exits quietly without counting a drop or logging.
func TestSendPiecesCancelBehavior(t *testing.T) {
	t.Run("without wake audio counts and logs like timeout", func(t *testing.T) {
		var logs lockedBuffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		c := &conversation{out: make(chan func() error)}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		ok := c.sendPieces(ctx, 2*confirmChunk, 0, func(from, to int) func() error {
			return func() error { return nil }
		})
		if !ok {
			t.Fatal("sendPieces returned false with wakeBytes == 0, want true")
		}
		if got := c.audioDropped.Load(); got != 1 {
			t.Fatalf("audioDropped = %d, want 1", got)
		}
		if !strings.Contains(logs.String(), "a turn's history was not sent") {
			t.Fatalf("expected unsent-history warning, got:\n%s", logs.String())
		}
	})

	t.Run("with wake audio cancels quietly", func(t *testing.T) {
		var logs lockedBuffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		c := &conversation{out: make(chan func() error)}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		ok := c.sendPieces(ctx, 2*confirmChunk, 2*confirmChunk, func(from, to int) func() error {
			return func() error { return nil }
		})
		if !ok {
			t.Fatal("sendPieces returned false on cancel with wakeBytes > 0, want true")
		}
		if got := c.audioDropped.Load(); got != 0 {
			t.Fatalf("audioDropped = %d, want 0", got)
		}
		if logs.String() != "" {
			t.Fatalf("expected no warning on wake-audio cancel, got:\n%s", logs.String())
		}
	})
}

// pump records history before sending it (so even a history send cut short by cancellation or a
// full queue keeps what was heard), while continuing to leave pre-detection wake word audio out of
// recordings.
func TestPumpRecordsHistoryBeforeSend(t *testing.T) {
	t.Run("plain turn records history before send", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "recordings")
		oldDir := layout.RecordingDir
		layout.RecordingDir = dir
		t.Cleanup(func() { layout.RecordingDir = oldDir })

		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Wake(0).Recordings(1); err != nil {
			t.Fatal(err)
		}

		pre := filledSamples(mic.Rate/4, 300)
		recording.Get().Opens("plain1", 0)
		t.Cleanup(func() { recording.Get().Closes() })
		c := &conversation{source: mic.New(), out: make(chan func() error), events: make(chan event, 8)}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		in := make(chan []int16)
		close(in)

		c.pump(ctx, (&channels{}).backend(), 0, false, false, false, "plain1", -1, 0, pre, in)
		recording.Get().Closes()

		raw, err := os.ReadFile(filepath.Join(dir, "plain1.wav"))
		if err != nil {
			t.Fatalf("reading saved recording: %v", err)
		}
		const wavHeader = 44
		if len(raw) < wavHeader {
			t.Fatalf("recording too short: %d bytes", len(raw))
		}
		want := pcm(pre)
		if !bytes.Equal(raw[wavHeader:], want) {
			t.Fatalf("recording has %d PCM bytes, want %d matching pre", len(raw)-wavHeader, len(want))
		}
	})

	t.Run("wake turn records post-wake history before send and excludes wake part", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "recordings")
		oldDir := layout.RecordingDir
		layout.RecordingDir = dir
		t.Cleanup(func() { layout.RecordingDir = oldDir })

		config.Use(filepath.Join(t.TempDir(), "state.json"))
		if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Wake(0).Recordings(1); err != nil {
			t.Fatal(err)
		}

		wakePart := filledSamples(2*mic.Rate, 200)
		cmdPart := filledSamples(mic.Rate/4, 300)
		pre := append(append([]int16(nil), wakePart...), cmdPart...)

		recording.Get().Opens("wake1", 0)
		t.Cleanup(func() { recording.Get().Closes() })
		// Unbuffered c.out forces sendHistory to time out on the wake part and return false.
		c := &conversation{source: mic.New(), out: make(chan func() error), events: make(chan event, 8)}
		in := make(chan []int16)
		close(in)

		c.pumpWake(context.Background(), (&channels{}).backend(), 0, false, false, false, "wake1", -1, 0,
			pre, len(wakePart), nil, true, in)
		recording.Get().Closes()

		raw, err := os.ReadFile(filepath.Join(dir, "wake1.wav"))
		if err != nil {
			t.Fatalf("reading saved recording: %v", err)
		}
		const wavHeader = 44
		if len(raw) < wavHeader {
			t.Fatalf("recording too short: %d bytes", len(raw))
		}
		want := pcm(cmdPart)
		if !bytes.Equal(raw[wavHeader:], want) {
			t.Fatalf("recording has %d PCM bytes, want %d matching cmdPart only", len(raw)-wavHeader, len(want))
		}
	})
}

// The microphones' busy time is kept while neither Confirm nor wake word audio is on, so Home Assistant
// asking for wake word audio right after a call finds the call's end, not nothing.
func TestBusyAtKeptWithWakeAudioOff(t *testing.T) {
	r := newWakeRig(t, "")
	if r.wakeWordAudio.Load() {
		t.Fatal("wake word audio is on in a new rig; this test proves nothing")
	}
	r.mu.Lock()
	r.busyMic = true
	r.mu.Unlock()
	r.watchEvent(event{kind: evWatch})
	if r.busyAt.IsZero() || !r.busyAt.Equal(r.at) {
		t.Fatalf("busyAt = %v with the microphones busy and wake audio off, want %v", r.busyAt, r.at)
	}
}

// Microphones that are busy when the turn opens send no wake word audio, whatever busyAt says.
func TestNoWakeAudioWhileTheMicrophonesAreBusy(t *testing.T) {
	r := newWakeRig(t, "")
	r.wakeWordAudio.Store(true)
	n := nextTurn{woke: true, at: r.at}
	if !r.wantsWakeAudio(n, "okay nabu", 0) {
		t.Fatal("a plain local wake doesn't want wake audio; this test proves nothing")
	}
	r.mu.Lock()
	r.busyMic = true
	r.mu.Unlock()
	if r.wantsWakeAudio(n, "okay nabu", 0) {
		t.Fatal("wake audio wanted while the microphones are busy")
	}
}

// A wake word won while a device in the contest had a turn running (overTurn) opens its turn without
// wake word audio and logs why once in "turn started", while an idle wake with no busy device keeps
// sending wake word audio (#102).
func TestWakeAudioSkippedOverATurn(t *testing.T) {
	setup := func(t *testing.T) (*Voice, *wakeRig, *lockedBuffer) {
		t.Helper()
		var logs lockedBuffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		r := newWakeRig(t, "Home Assistant 2026.12.1")
		r.at = time.Now().Truncate(time.Millisecond)
		r.wakeWordAudio.Store(true)
		r.ring = filledSamples(2*mic.Rate, 200)
		r.live = taggedFrames(1, 400)
		r.wakeCrossed(0, 0.92, 0.85, r.at, time.Time{})
		v := &Voice{vs: r.vs, turn: r.conversation}
		return v, r, &logs
	}

	t.Run("wantsWakeAudio checks overTurn", func(t *testing.T) {
		_, r, _ := setup(t)
		if !r.wantsWakeAudio(nextTurn{woke: true, at: r.at}, "okay nabu", 0) {
			t.Fatal("idle local wake did not want wake audio")
		}
		if r.wantsWakeAudio(nextTurn{woke: true, at: r.at, overTurn: true}, "okay nabu", 0) {
			t.Fatal("overTurn wake still wanted wake audio")
		}
	})

	t.Run("WokeOver opens plain start and logs reason", func(t *testing.T) {
		v, r, logs := setup(t)
		v.WokeOver(0, r.at, 14.5, time.Time{})
		e := next(t, r.conversation, evStart)
		if !e.overTurn {
			t.Fatal("WokeOver posted evStart with overTurn=false")
		}
		r.handle(e)
		r.drain()

		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
		gotLogs := logs.String()
		if !strings.Contains(gotLogs, `msg="turn started"`) ||
			!strings.Contains(gotLogs, "wake_audio=false") ||
			!strings.Contains(gotLogs, `reason="said over a turn"`) {
			t.Fatalf("expected turn started log with wake_audio=false reason=\"said over a turn\", got:\n%s", gotLogs)
		}
	})

	t.Run("WokeChimed without busy peer keeps wake audio", func(t *testing.T) {
		v, r, logs := setup(t)
		v.WokeChimed(0, r.at, 14.5, time.Time{})
		e := next(t, r.conversation, evStart)
		if e.overTurn {
			t.Fatal("WokeChimed posted evStart with overTurn=true")
		}
		r.handle(e)
		r.drain()

		if len(r.wakeStarts) != 1 || len(r.plainStarts) != 0 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 1 and 0", len(r.wakeStarts), len(r.plainStarts))
		}
		gotLogs := logs.String()
		if strings.Contains(gotLogs, "said over a turn") {
			t.Fatalf("idle wake logged said over a turn:\n%s", gotLogs)
		}
	})

	t.Run("interrupting this device's own replying turn keeps overTurn across pending", func(t *testing.T) {
		v, r, logs := setup(t)
		r.handle(event{kind: evStart, slot: 0, woke: true, at: r.at})
		r.drain()
		r.think()
		r.enter(phaseReplying)

		r.mu.Lock()
		r.wakeStarts = nil
		r.plainStarts = nil
		r.mu.Unlock()
		logs.mu.Lock()
		logs.buf.Reset()
		logs.mu.Unlock()

		v.WokeOver(0, r.at, 8.0, time.Time{})
		r.handle(next(t, r.conversation, evStart))
		if r.phase != phaseIdle || r.pending == nil || !r.pending.overTurn {
			t.Fatalf("after interrupt: phase=%s pending=%+v, want idle with pending overTurn=true", r.phase, r.pending)
		}

		r.handle(event{kind: evRunEnd})
		r.drain()

		if r.phase != phaseListening {
			t.Fatalf("phase after old run ended = %s, want listening", r.phase)
		}
		if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
			t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
		}
		gotLogs := logs.String()
		if !strings.Contains(gotLogs, `msg="turn started"`) ||
			!strings.Contains(gotLogs, "wake_audio=false") ||
			!strings.Contains(gotLogs, `reason="said over a turn"`) {
			t.Fatalf("expected turn started log with wake_audio=false reason=\"said over a turn\", got:\n%s", gotLogs)
		}
	})
}

// An add-on turn token (token != 0) must never match or consume a local wake crossing recorded for
// the same slot, leaving the local crossing intact for a local start.
func TestCrossingEntryForAddonTokenNeverConsumesLocal(t *testing.T) {
	c := &conversation{}
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c.wakeCrossed(0, 0.91, 0.85, t0, time.Time{})

	if cr, ok := c.crossingEntryFor(0, t0, 42); ok || cr.probability != 0 {
		t.Fatalf("add-on token matched local crossing: cr=%+v ok=%v, want no match", cr, ok)
	}
	cr, ok := c.crossingEntryFor(0, t0, 0)
	if !ok || cr.addon || cr.probability != float32(0.91) || cr.cutoff != float32(0.85) {
		t.Fatalf("local crossing after add-on lookup: cr=%+v ok=%v, want intact local crossing", cr, ok)
	}
}

// Home Assistant is asked for auto gain only: its noise suppression runs on the wake word check too
// and cost real wakes and words (#1043), while auto gain alone helped.
func TestHomeAssistantIsAskedForAutoGainWithoutNoiseSuppression(t *testing.T) {
	as := audioSettings()
	if as.GetNoiseSuppressionLevel() != 0 {
		t.Errorf("noise suppression = %d, want 0", as.GetNoiseSuppressionLevel())
	}
	if as.GetAutoGain() != 31 || as.GetVolumeMultiplier() != 1 {
		t.Errorf("auto gain = %d, volume multiplier = %v, want 31 and 1", as.GetAutoGain(), as.GetVolumeMultiplier())
	}
}
