package addonhost

import (
	"slices"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/talkback"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Room audio ("mic1", docs/mic1-plan.md) on this device: taps the shared 16 kHz mono wake-word
// stream (hardware/mic.Source.Listen) only while at least one add-on has called mic.start and the
// device is not muted. While nobody listens (or while muted), the tap is unsubscribed and costs
// nothing.
//
// Privacy boundary: every frame is gated on privacy.SoftwareCut() and mute.Get().Muted() (failing
// closed on error) before it ever reaches pkg/addonapi/serve, and mute.Get().Changed calls
// Server.MicMuted so rings drain and mic.state says muted immediately.
//
// Visibility: exposes diagnostic Home Assistant entities "Add-on listening" (BinarySensor) and
// "Add-on listening names" (companion TextSensor, since ESPHome's native BinarySensor wire message
// carries only a boolean state without attributes), plus MicListeningChanged so the Show and Spot
// screens draw and clear the pill's listening mark at once.

// MicListeningChanged fires whenever the set of add-ons actively receiving room audio changes.
// Listeners must not block.
var MicListeningChanged hook.Hook[struct{}]

// micDevice is the hardware and feature boundary for room audio, swapped by tests.
type micDevice struct {
	listen        func(name string) (<-chan []int16, func())
	listenStamped func(name string) (<-chan mic.StampedFrame, func())
	muted         func() bool
	watchMuted    func(func(bool))
	softwareCut   func() bool
	// callBusy is whether a phone call, Drop In or intercom (phone), a talk through a camera
	// (talkback), or wake word take recording (takes) has the microphones: private recordings and
	// conversations are not the room an add-on was allowed to hear.
	callBusy       func() bool
	speakerPlaying func() bool
	voiceTurn      func() bool
}

type hostMic struct {
	updateMu        sync.Mutex // serializes micActiveChanged (names, tap swap, HA sensor writes)
	mu              sync.Mutex
	dev             micDevice
	stopTap         func()
	micIDs          []string // the add-ons with mic.start under way
	talking         string   // the add-on in a live voice turn (talk.go), or empty
	activeNames     []string // the names of both
	listeningSensor *esphome.BinarySensor
	namesSensor     *esphome.TextSensor
}

type hostMicBridge struct{ h *Host }

func (b *hostMicBridge) Muted() bool {
	b.h.mic.mu.Lock()
	fn := b.h.mic.dev.muted
	b.h.mic.mu.Unlock()
	if fn == nil {
		return true
	}
	return fn()
}

func (b *hostMicBridge) ActiveChanged(ids []string) {
	b.h.micActiveChanged(ids)
}

// startMic wires room audio (mic1) on devices with microphones (Shows, Spot and Dots; skipped on
// microphone-less hardware such as the Skylight Calendar).
func (h *Host) startMic() {
	if !layout.HasMicrophone() {
		return
	}
	dev := micDevice{
		listen: func(name string) (<-chan []int16, func()) {
			return mic.Get().Listen(name)
		},
		listenStamped: func(name string) (<-chan mic.StampedFrame, func()) {
			return mic.Get().ListenStamped(name)
		},
		muted: func() bool {
			// Fail closed: if the mute state cannot be read, treat the microphones as muted.
			on, err := mute.Get().Muted()
			return err != nil || on
		},
		watchMuted: func(fn func(bool)) {
			mute.Get().Changed.Listen(fn)
		},
		softwareCut: privacy.SoftwareCut,
		callBusy:    micCallBusy,
		speakerPlaying: func() bool {
			return speaker.Get().Sounding() || speaker.Sound().Busy() || ring.IsSounding()
		},
		voiceTurn: func() bool {
			return voice.Get().Busy()
		},
	}
	h.startMicWith(dev)
}

func (h *Host) startMicWith(dev micDevice) {
	h.mic.mu.Lock()
	h.mic.dev = dev
	h.mic.listeningSensor = &esphome.BinarySensor{
		Base: esphome.Base{
			ObjectID: "addon_listening",
			Name:     "Add-on listening",
			Icon:     "mdi:microphone",
			Category: esphome.CategoryDiagnostic,
		},
	}
	h.mic.namesSensor = &esphome.TextSensor{
		Base: esphome.Base{
			ObjectID: "addon_listening_names",
			Name:     "Add-on listening names",
			Icon:     "mdi:microphone",
			Category: esphome.CategoryDiagnostic,
		},
	}
	h.mic.listeningSensor.Set(false)
	h.mic.namesSensor.Set("")
	h.mic.mu.Unlock()
	// Register for mute changes before SetMic reads the initial mute state so a transition in
	// between cannot be missed.
	if dev.watchMuted != nil {
		dev.watchMuted(func(on bool) {
			h.srv.MicMuted(on)
		})
	}
	h.srv.SetMic(&hostMicBridge{h: h})
}

func (h *Host) micActiveChanged(ids []string) {
	h.mic.updateMu.Lock()
	var oldStop func()

	h.mic.mu.Lock()
	h.mic.micIDs = slices.Clone(ids)
	if len(ids) > 0 && h.mic.stopTap == nil {
		dev := h.mic.dev
		if dev.listenStamped != nil {
			done := make(chan struct{})
			frames, unlisten := dev.listenStamped("add-on mic")
			var once sync.Once
			h.mic.stopTap = func() {
				once.Do(func() {
					close(done)
					unlisten()
				})
			}
			safe.Go("add-on mic tap", func() { h.runStampedMicTap(frames, done, dev) })
		} else if dev.listen != nil {
			done := make(chan struct{})
			frames, unlisten := dev.listen("add-on mic")
			var once sync.Once
			h.mic.stopTap = func() {
				once.Do(func() {
					close(done)
					unlisten()
				})
			}
			safe.Go("add-on mic tap", func() { h.runMicTap(frames, done, dev) })
		}
	} else if len(ids) == 0 && h.mic.stopTap != nil {
		oldStop = h.mic.stopTap
		h.mic.stopTap = nil
	}
	h.mic.mu.Unlock()

	if oldStop != nil {
		oldStop()
	}
	h.showListeningLocked()
	h.mic.updateMu.Unlock()

	MicListeningChanged.Emit(struct{}{})
}

// showListeningLocked puts who hears the room now on the names the screen shows and on both Home Assistant
// sensors. The caller holds updateMu, so that changes at the same moment can't leave a sensor stale.
func (h *Host) showListeningLocked() {
	nameMap := h.names()
	h.mic.mu.Lock()
	ids := slices.Clone(h.mic.micIDs)
	if t := h.mic.talking; t != "" && !slices.Contains(ids, t) {
		ids = append(ids, t)
	}
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		name := nameMap[id]
		if name == "" {
			name = id
		}
		names = append(names, name)
	}
	slices.Sort(names)
	h.mic.activeNames = names
	sensor, namesSensor := h.mic.listeningSensor, h.mic.namesSensor
	h.mic.mu.Unlock()

	if sensor != nil {
		sensor.Set(len(names) > 0)
	}
	if namesSensor != nil {
		namesSensor.Set(fitHAState(strings.Join(names, ", "), 255))
	}
}

// micCallTail is how long after a call, camera talk-back, or takes recording ends that frames are
// still held back: those captured in its last moments may still be waiting in the tap's buffer.
var micCallTail = time.Second

var (
	micPhoneBusy    = func() bool { return phone.Get().Busy() }
	micTalkbackBusy = func() bool { return talkback.Get().Busy() }
	micTakesHolding = func() bool { return takes.Get().Holding() }
)

func micCallBusy() bool {
	return micPhoneBusy() || micTalkbackBusy() || micTakesHolding()
}

func (h *Host) runMicTap(frames <-chan []int16, done <-chan struct{}, d micDevice) {
	var callQuietUntil time.Time
	var draining bool
	for {
		select {
		case <-done:
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			if len(frame) != addonapi.MicFrameSamples {
				continue
			}
			if flags, send := micFrameFlags(d, &callQuietUntil); !send {
				if !draining {
					h.srv.MicDrain()
					draining = true
				}
				continue
			} else {
				draining = false
				h.srv.PushMicFrame(frame, flags)
			}
		}
	}
}

func (h *Host) runStampedMicTap(frames <-chan mic.StampedFrame, done <-chan struct{}, d micDevice) {
	var callQuietUntil time.Time
	var draining bool
	for {
		select {
		case <-done:
			return
		case sf, ok := <-frames:
			if !ok {
				return
			}
			if len(sf.Samples) != addonapi.MicFrameSamples {
				continue
			}
			if flags, send := micFrameFlags(d, &callQuietUntil); !send {
				if !draining {
					h.srv.MicDrain()
					draining = true
				}
				continue
			} else {
				draining = false
				h.srv.PushMicFrameAt(sf.Samples, flags, sf.SamplePos, sf.At)
			}
		}
	}
}

// micFrameFlags checks all privacy and call gates before a frame may leave for add-ons, updating
// callQuietUntil so frames captured at the tail of a call or talk-back are held back too.
func micFrameFlags(d micDevice, callQuietUntil *time.Time) (uint16, bool) {
	// No frame while a call, Drop In, intercom or a talk through a camera is up, from its first
	// ring to its end: an add-on hears the room, never a conversation. Checked first, so the
	// tail after it is kept even when the call ended under mute or a software cut.
	if d.callBusy != nil && d.callBusy() {
		*callQuietUntil = time.Now().Add(micCallTail)
		return 0, false
	}
	// Enforce both SoftwareCut (including transient privacy.Hush) and mute state before
	// forwarding any frame, so zero frames — not even zeroed frames — ever leave while cut.
	if (d.softwareCut != nil && d.softwareCut()) || (d.muted != nil && d.muted()) {
		return 0, false
	}
	if time.Now().Before(*callQuietUntil) {
		return 0, false
	}
	var flags uint16
	if d.speakerPlaying != nil && d.speakerPlaying() {
		flags |= addonapi.MicFlagSpeakerPlaying
	}
	if d.voiceTurn != nil && d.voiceTurn() {
		flags |= addonapi.MicFlagVoiceTurn
	}
	return flags, true
}

// MicListening reports whether any add-on is actively receiving room audio right now (for the
// device pill on Shows and Spot).
func (h *Host) MicListening() bool {
	h.mic.mu.Lock()
	talking := h.mic.talking != ""
	h.mic.mu.Unlock()
	return talking || len(h.srv.MicListeners()) > 0
}

// MicListeners returns the sorted display names of add-ons actively receiving room audio now.
func (h *Host) MicListeners() []string {
	h.mic.mu.Lock()
	defer h.mic.mu.Unlock()
	return slices.Clone(h.mic.activeNames)
}

// micEntities returns the diagnostic Home Assistant entities for room audio when enabled on a
// device with microphones.
func (h *Host) micEntities() []esphome.Entity {
	if !layout.HasMicrophone() {
		return nil
	}
	h.mic.mu.Lock()
	defer h.mic.mu.Unlock()
	if h.mic.listeningSensor == nil {
		return nil
	}
	return []esphome.Entity{h.mic.listeningSensor, h.mic.namesSensor}
}

// fitHAState truncates s to at most maxRunes Unicode runes so Home Assistant's 255-character state
// limit is never exceeded.
func fitHAState(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(r[:max(maxRunes, 0)])
	}
	return string(r[:maxRunes-1]) + "…"
}
