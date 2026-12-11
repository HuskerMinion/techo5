package voice

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

func attachSampleRing(r *wakeRig, baseSample uint64) {
	r.listenFromSample = func(_ string, fromSample uint64) (<-chan []int16, []int16, uint64, uint64, func()) {
		r.mu.Lock()
		endSample := baseSample + uint64(len(r.ring))
		startSample := max(fromSample, baseSample)
		var pre []int16
		if startSample < endSample {
			pre = append([]int16(nil), r.ring[startSample-baseSample:]...)
		} else {
			startSample = endSample
		}
		ch := make(chan []int16, len(r.live))
		for _, f := range r.live {
			ch <- f
		}
		close(ch)
		r.mu.Unlock()
		return ch, pre, startSample, endSample, func() {}
	}
}

// Add-on wake word with tail=false (the default) sends wake word audio ending strictly at the
// reported endSample with zero wait, followed by command audio starting at endSample.
func TestAddonWakeAudioTailFalseZeroWait(t *testing.T) {
	wake.Lib().SetAddonWords([]wake.Model{{
		ID: "addon_porcupine_jarvis", Phrase: "Hey Jarvis (Porcupine)", Kind: wake.KindAddon, Addon: "porcupine",
	}})
	t.Cleanup(func() { wake.Lib().SetAddonWords(nil) })

	r := newWakeRig(t, "")
	conn := new(esphome.Conn)
	r.subscribe(conn, true, subscribeWakeWordAudio)
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	// 2.5 s of audio in ring: [0..32000) wake word, [32000..40000) command said after wake.
	wakePart := filledSamples(samplesIn(2*time.Second), 111)
	cmdPart := filledSamples(samplesIn(500*time.Millisecond), 222)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 0)

	endAt := r.at.Add(-500 * time.Millisecond)
	r.wakeCrossedAddon(0, 0.92, 0.5, endAt, uint64(len(wakePart)), false)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if r.waited != 0 {
		t.Fatalf("tail=false waited %v, want 0", r.waited)
	}
	if len(r.wakeStarts) != 1 {
		t.Fatalf("wakeStarts = %d, want 1", len(r.wakeStarts))
	}
	w := r.wakeStarts[0]
	wantBytes := uint32(len(wakePart) * 2)
	if w.id != "addon_porcupine_jarvis" || w.phrase != "Hey Jarvis (Porcupine)" || w.audioBytes != wantBytes {
		t.Fatalf("wakeStart = %+v, want id=addon_porcupine_jarvis phrase=\"Hey Jarvis (Porcupine)\" audioBytes=%d", w, wantBytes)
	}
	if w.probability < 0.91 || w.cutoff != 0.5 {
		t.Fatalf("scores = prob %v cutoff %v", w.probability, w.cutoff)
	}
	// Total sent audio equals wakePart + cmdPart (exact PCM boundary).
	if len(r.data) != (len(wakePart)+len(cmdPart))*2 {
		t.Fatalf("sent %d bytes, want %d", len(r.data), (len(wakePart)+len(cmdPart))*2)
	}
}

// Add-on wake word with tail=true waits wakeAudioTail and includes it in wake_word_audio_bytes.
func TestAddonWakeAudioTailTrueWaits(t *testing.T) {
	r := newWakeRig(t, "")
	conn := new(esphome.Conn)
	r.subscribe(conn, true, subscribeWakeWordAudio)
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(2*time.Second), 111)
	r.ring = append([]int16(nil), wakePart...)
	attachSampleRing(r, 0)

	endAt := r.at
	r.wakeCrossedAddon(0, 0.9, 0.5, endAt, uint64(len(wakePart)), true)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if r.waited != wakeAudioTail {
		t.Fatalf("tail=true waited %v, want %v", r.waited, wakeAudioTail)
	}
	if len(r.wakeStarts) != 1 {
		t.Fatalf("wakeStarts = %d, want 1", len(r.wakeStarts))
	}
	wantBytes := uint32((len(wakePart) + samplesIn(wakeAudioTail)) * 2)
	if r.wakeStarts[0].audioBytes != wantBytes {
		t.Fatalf("audioBytes = %d, want %d", r.wakeStarts[0].audioBytes, wantBytes)
	}
}

// Plain start for an add-on wake word (wake word audio off) slices history cleanly from endSample
// without leaking the wake word into speech-to-text.
func TestAddonWakePlainStartSlicesAtEndSample(t *testing.T) {
	r := newWakeRig(t, "")
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(1500*time.Millisecond), 111)
	cmdPart := filledSamples(samplesIn(400*time.Millisecond), 333)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 1000)

	endSample := uint64(1000 + len(wakePart))
	endAt := r.at.Add(-400 * time.Millisecond)
	r.wakeCrossedAddon(0, 0.9, 0.5, endAt, endSample, false)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if len(r.plainStarts) != 1 || len(r.wakeStarts) != 0 {
		t.Fatalf("plainStarts=%d wakeStarts=%d", len(r.plainStarts), len(r.wakeStarts))
	}
	if len(r.data) != len(cmdPart)*2 {
		t.Fatalf("sent %d bytes, want %d (only cmdPart after endSample)", len(r.data), len(cmdPart)*2)
	}
	// First sample sent must be 333 (cmdPart), not 111 (wakePart).
	first := int16(r.data[0]) | int16(r.data[1])<<8
	if first != 333 {
		t.Fatalf("first sample = %d, want 333", first)
	}
}

// When busyAt clamps the pre-detection wake window below wakeAudioMin, an add-on wake falls back to
// a plain start sliced cleanly at endSample.
func TestAddonWakeAudioBusyClampFallsBackToPlainStart(t *testing.T) {
	r := newWakeRig(t, "")
	conn := new(esphome.Conn)
	r.subscribe(conn, true, subscribeWakeWordAudio)
	r.vs.ActiveWakeWords = []string{"addon_porcupine_jarvis"}
	words := []string{"addon_porcupine_jarvis"}
	r.words.Store(&words)

	wakePart := filledSamples(samplesIn(2*time.Second), 111)
	cmdPart := filledSamples(samplesIn(200*time.Millisecond), 444)
	r.ring = append(append([]int16(nil), wakePart...), cmdPart...)
	attachSampleRing(r, 0)

	endAt := r.at.Add(-200 * time.Millisecond)
	// busyAt only 300 ms before endAt -> clamped below wakeAudioMin (1 s).
	r.busyAt = endAt.Add(-300 * time.Millisecond)
	r.wakeCrossedAddon(0, 0.9, 0.5, endAt, uint64(len(wakePart)), false)
	if !r.start(nextTurn{slot: 0, woke: true, at: endAt}) {
		t.Fatal("start returned false")
	}
	r.drain()

	if len(r.wakeStarts) != 0 || len(r.plainStarts) != 1 {
		t.Fatalf("wakeStarts=%d plainStarts=%d, want 0 and 1", len(r.wakeStarts), len(r.plainStarts))
	}
	if len(r.data) != len(cmdPart)*2 {
		t.Fatalf("sent %d bytes, want %d", len(r.data), len(cmdPart)*2)
	}
}

// activeWakeWords preserves slot 1 when slot 0's add-on word is offline and falls back slot 0 to a
// built-in word, while leaving slot 1 off when slot 1's add-on word is offline.
func TestActiveWakeWordsAddonFallbackPreservesSlots(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	models := []wake.Model{
		{ID: wake.DefaultModel, Phrase: "Okay Nabu", Kind: wake.KindMicroWakeWord},
		{ID: "hey_jarvis", Phrase: "Hey Jarvis", Kind: wake.KindMicroWakeWord},
	}

	// Slot 0 = offline add-on, Slot 1 = built-in hey_jarvis -> slot 0 falls back to okay_nabu, slot 1 stays hey_jarvis.
	_ = config.Set().Wake(0).ID("addon_porcupine_custom")
	_ = config.Set().Wake(1).ID("hey_jarvis")
	_ = config.Set().NoneChosen(false)
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{wake.DefaultModel, "hey_jarvis"}) {
		t.Fatalf("slot 0 offline: got %v, want [okay_nabu hey_jarvis]", got)
	}

	// Slot 0 = offline add-on, Slot 1 = okay_nabu -> slot 0 picks other built-in so slots don't duplicate.
	_ = config.Set().Wake(0).ID("addon_porcupine_custom")
	_ = config.Set().Wake(1).ID(wake.DefaultModel)
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{"hey_jarvis", wake.DefaultModel}) {
		t.Fatalf("slot 0 offline with default in slot 1: got %v, want [hey_jarvis okay_nabu]", got)
	}

	// Slot 0 = okay_nabu, Slot 1 = offline add-on -> slot 1 left off.
	_ = config.Set().Wake(0).ID(wake.DefaultModel)
	_ = config.Set().Wake(1).ID("addon_porcupine_custom")
	if got := activeWakeWords(models, 2); !slices.Equal(got, []string{wake.DefaultModel}) {
		t.Fatalf("slot 1 offline: got %v, want [okay_nabu]", got)
	}

	// Once add-on registers its word, slot 0 restores to it without modifying state.json.
	withAddon := append(slices.Clone(models), wake.Model{
		ID: "addon_porcupine_custom", Phrase: "Custom (Porcupine)", Kind: wake.KindAddon, Addon: "porcupine",
	})
	_ = config.Set().Wake(0).ID("addon_porcupine_custom")
	_ = config.Set().Wake(1).ID("hey_jarvis")
	if got := activeWakeWords(withAddon, 2); !slices.Equal(got, []string{"addon_porcupine_custom", "hey_jarvis"}) {
		t.Fatalf("after add-on online: got %v", got)
	}
}
