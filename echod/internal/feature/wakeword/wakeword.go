// Package wakeword is the wake word slots: how sensitive each one is, what it does when it fires, and
// how the reply that follows should arrive.
//
// Home Assistant pairs each of its wake word slots with its own pipeline, so everything here is per
// slot: two wake words can mean two different assistants, and they should not look or sound the same.
//
// Detection itself is not here — it runs against the microphones and calls in when it fires. There is
// no switch for it either: a slot with no wake word is off, and every slot off is detection off, which
// is what Home Assistant's own wake word selects already say. A second control could only disagree.
package wakeword

import (
	"fmt"
	"log/slog"
	"slices"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

func init() {
	component.Register(component.Device, Get(), component.Order(20))
}

// Slots is how many wake words Home Assistant offers at once, and so how many assistants there are to
// configure. Its own UI stops at two.
const Slots = 2

// Requested is a slot woken by hand rather than by hearing anything. What that means is the
// conversation's to decide, so this only says which slot.
var Requested hook.Hook[int]

// CancelRequested is the Cancel request button: Wake's way back. What a request is, and whether one
// is running, is the conversation's to know.
var CancelRequested hook.Hook[struct{}]

type WakeWord struct {
	slots  []slot
	cancel *esphome.Button
}

type slot struct {
	wake *esphome.Button

	threshold        *esphome.Number
	playingThreshold *esphome.Number
	roomThreshold    *esphome.Number
	tone             *esphome.Select
	effect           *esphome.Select
	thinking         *esphome.Select
	replying         *esphome.Select
	delivery         *esphome.Select
	buffer           *esphome.Number
	followUp         *esphome.Number
	followUps        *esphome.Number
	followUpTone     *esphome.Select
	maxListen        *esphome.Number
	maxThink         *esphome.Number
}

var (
	once   sync.Once
	shared *WakeWord
)

func Get() *WakeWord {
	once.Do(func() {
		shared = &WakeWord{cancel: newCancel()}
		for i := range Slots {
			shared.slots = append(shared.slots, newSlot(i))
		}
		led.LooksChanged.Listen(func(struct{}) { shared.refreshLooks() })
	})
	return shared
}

// ReconnectWhenIdle has Home Assistant connect again once the device is idle, which is when it reads a
// select's options again; set by the setup page's reconnect (feature/setup), which imports this one.
var ReconnectWhenIdle = func() { component.Reconnect.Emit(struct{}{}) }

// ReconnectNow is ReconnectWhenIdle without the wait for a settled moment, for a choice just made in Home
// Assistant; set by the setup page's reconnect too.
var ReconnectNow = func() { component.Reconnect.Emit(struct{}{}) }

// refreshLooks offers the installed add-ons' looks (hardware/led look.go) on each wake word's effect,
// thinking and replying lists, after the device's own effects, shows the saved choices by their names,
// and has Home Assistant read the lists again when they changed: the add-ons are known only once
// loaded, after these selects are made.
func (w *WakeWord) refreshLooks() {
	looks := led.LookOptions()
	own := led.EffectNames()
	offer := func(sel *esphome.Select, head ...string) bool {
		opts := append(append(head, own...), looks...)
		if slices.Equal(component.OptionsOf(sel), opts) {
			return false
		}
		component.SetOptionsOf(sel, opts)
		return true
	}
	changed := false
	for i, s := range w.slots {
		changed = offer(s.effect, component.EffectNone) || changed
		changed = offer(s.thinking, component.EffectDefault, component.EffectNone) || changed
		changed = offer(s.replying, component.EffectDefault, component.EffectNone) || changed
		saved := config.Get().Wake.Slot(i)
		component.SettleEffect(s.effect, saved.Effect)
		component.SettleOverride(s.thinking, saved.ThinkingEffect)
		component.SettleOverride(s.replying, saved.ReplyingEffect)
	}
	if changed {
		ReconnectWhenIdle()
	}
}

// newCancel builds the Cancel request button. One for the device rather than one per assistant,
// since only one request runs at a time, and on the device itself, beside the Assist satellite
// whose state says whether there is anything to cancel: Home Assistant can start a request (Wake)
// but has no action of its own to end one.
func newCancel() *esphome.Button {
	return &esphome.Button{
		Base: esphome.Base{
			ObjectID: "cancel_request",
			Name:     "Cancel request",
			Icon:     "mdi:account-voice-off",
		},
		OnPress: func() { CancelRequested.Emit(struct{}{}) },
	}
}

// newSlot builds one slot's entities. The name leads with the assistant so that everything belonging
// to one of them reads together, beside Home Assistant's own Assistant and Wake word selects for the
// same slot.
func newSlot(n int) slot {
	// Names carry no assistant number: these sit on the assistant's own sub-device, and Home Assistant
	// puts its name in front of every one of them.
	on := component.AssistantDevice(n)

	s := slot{
		// Not diagnostic: waking the device by hand is something to do, not something to inspect.
		wake: &esphome.Button{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("wake_assistant_%d", n+1),
				Name:     "Wake",
				Icon:     "mdi:account-voice",
			},
			OnPress: func() { Requested.Emit(n) },
		},
		threshold: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("wake_threshold_%d", n+1),
				Name:     "Wake word threshold",
				Icon:     "mdi:tune",
				Category: esphome.CategoryConfig,
			},
			Min: 0.5, Max: 0.99, Step: 0.01,
			Mode: esphome.NumberBox,
		},
		playingThreshold: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("wake_playing_threshold_%d", n+1),
				Name:     "Wake word threshold (playing)",
				Icon:     "mdi:tune",
				Category: esphome.CategoryConfig,
			},
			Min: 0.5, Max: 0.99, Step: 0.01,
			Mode: esphome.NumberBox,
		},
		roomThreshold: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("wake_room_threshold_%d", n+1),
				Name:     "Wake word threshold (room sound)",
				Icon:     "mdi:tune",
				Category: esphome.CategoryConfig,
			},
			Min: 0.5, Max: 0.99, Step: 0.01,
			Mode: esphome.NumberBox,
		},
		tone: &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("wake_tone_%d", n+1),
				Name:     "Wake word tone",
				Icon:     "mdi:music-note",
				Category: esphome.CategoryConfig,
			},
			Options: config.Labels(speaker.WakeTones()),
		},
		effect: &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("wake_effect_%d", n+1),
				Name:     "Wake word effect",
				Icon:     "mdi:animation",
				Category: esphome.CategoryConfig,
			},
			Options: append([]string{component.EffectNone}, led.EffectNames()...),
		},
		thinking: &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("thinking_effect_%d", n+1),
				Name:     "Thinking effect",
				Icon:     "mdi:thought-bubble",
				Category: esphome.CategoryConfig,
			},
		},
		replying: &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("replying_effect_%d", n+1),
				Name:     "Replying effect",
				Icon:     "mdi:message-text",
				Category: esphome.CategoryConfig,
			},
		},
		delivery: &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("reply_delivery_%d", n+1),
				Name:     "Reply delivery",
				Icon:     "mdi:download-network",
				Category: esphome.CategoryConfig,
			},
			Options: config.Labels(deliveries()),
		},
		buffer: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("reply_buffer_%d", n+1),
				Name:     "Reply buffer",
				Icon:     "mdi:buffer",
				Category: esphome.CategoryConfig,
			},
			Min: 0, Max: 3000, Step: 50, Unit: "ms",
			Mode: esphome.NumberBox,
		},
		followUp: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("follow_up_%d", n+1),
				Name:     "Follow-up time",
				Icon:     "mdi:comment-question-outline",
				Category: esphome.CategoryConfig,
			},
			Min: 0, Max: 30, Step: 1, Unit: "s",
			Mode: esphome.NumberBox,
		},
		followUps: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("follow_ups_%d", n+1),
				Name:     "Follow-ups in a row",
				Icon:     "mdi:repeat",
				Category: esphome.CategoryConfig,
			},
			Min: 0, Max: 10, Step: 1,
			Mode: esphome.NumberBox,
		},
		followUpTone: &esphome.Select{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("follow_up_tone_%d", n+1),
				Name:     "Follow-up tone",
				Icon:     "mdi:music-note",
				Category: esphome.CategoryConfig,
			},
			Options: append([]string{component.EffectDefault}, config.Labels(speaker.WakeTones())...),
		},
		maxListen: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("max_listen_%d", n+1),
				Name:     "Max listening time",
				Icon:     "mdi:timer-outline",
				Category: esphome.CategoryConfig,
			},
			Min: 5, Max: 60, Step: 1, Unit: "s",
			Mode: esphome.NumberBox,
		},
		maxThink: &esphome.Number{
			Base: esphome.Base{
				ObjectID: fmt.Sprintf("max_think_%d", n+1),
				Name:     "Max thinking time",
				Icon:     "mdi:timer-sand",
				Category: esphome.CategoryConfig,
			},
			Min: 5, Max: 300, Step: 5, Unit: "s",
			Mode: esphome.NumberBox,
		},
	}

	// All the slot settings on an assistant page of their own.
	for _, b := range []*esphome.Base{
		&s.wake.Base, &s.threshold.Base, &s.playingThreshold.Base, &s.roomThreshold.Base, &s.tone.Base,
		&s.effect.Base, &s.thinking.Base, &s.replying.Base, &s.delivery.Base,
		&s.buffer.Base, &s.followUp.Base, &s.followUps.Base, &s.followUpTone.Base,
		&s.maxListen.Base, &s.maxThink.Base,
	} {
		b.DeviceID = on
	}

	s.threshold.OnCommand = func(v float32) {
		s.threshold.Set(v)
		if err := config.Set().Wake(n).Threshold(float64(v)); err != nil {
			slog.Error("saving the wake threshold failed", "slot", n+1, "err", err)
		} else if config.Get().Wake.Slot(n).PlayingThreshold == 0 {
			// Older configurations continue to use the 0.10 allowance until explicitly tuned.
			s.playingThreshold.Set(float32(config.Get().Wake.Slot(n).PlayingThresholdAt()))
		}
		// The one for room sound is the normal threshold until it is set, so it is shown moving with it.
		if config.Get().Wake.Slot(n).RoomThreshold == 0 {
			s.roomThreshold.Set(float32(config.Get().Wake.Slot(n).RoomThresholdAt()))
		}
		slog.Info("wake threshold", "slot", n+1, "cutoff", v)
	}
	s.playingThreshold.OnCommand = func(v float32) {
		s.playingThreshold.Set(v)
		if err := config.Set().Wake(n).PlayingThreshold(float64(v)); err != nil {
			slog.Error("saving the playing wake threshold failed", "slot", n+1, "err", err)
		}
		slog.Info("wake threshold while playing", "slot", n+1, "cutoff", v)
	}
	s.roomThreshold.OnCommand = func(v float32) {
		s.roomThreshold.Set(v)
		if err := config.Set().Wake(n).RoomThreshold(float64(v)); err != nil {
			slog.Error("saving the room sound wake threshold failed", "slot", n+1, "err", err)
		}
		slog.Info("wake threshold with room sound", "slot", n+1, "cutoff", v)
	}
	s.tone.OnCommand = func(label string) {
		tone, ok := config.ByLabel(speaker.WakeTones(), label)
		if !ok {
			slog.Warn("unknown wake tone", "slot", n+1, "value", label)
			return
		}
		s.tone.Set(tone.Label())
		if err := config.Set().Wake(n).Tone(tone); err != nil {
			slog.Error("saving the wake tone failed", "slot", n+1, "err", err)
		}
	}
	component.BindEffect(s.effect, led.EffectNames(), nil,
		func(v string) error { return followTalker(config.Set().Wake(n).Effect(v)) })
	component.BindOverride(s.thinking, led.EffectNames(),
		func(v string) error { return followTalker(config.Set().Wake(n).ThinkingEffect(v)) })
	component.BindOverride(s.replying, led.EffectNames(),
		func(v string) error { return followTalker(config.Set().Wake(n).ReplyingEffect(v)) })
	s.delivery.OnCommand = func(label string) {
		how, ok := config.ByLabel(deliveries(), label)
		if !ok {
			slog.Warn("unknown reply delivery", "slot", n+1, "value", label)
			return
		}
		s.delivery.Set(how.Label())
		if err := config.Set().Wake(n).Delivery(how); err != nil {
			slog.Error("saving the reply delivery failed", "slot", n+1, "err", err)
		}
		slog.Info("reply delivery", "slot", n+1, "using", how)
	}
	s.buffer.OnCommand = func(v float32) {
		s.buffer.Set(v)
		if err := config.Set().Wake(n).Buffer(int(v)); err != nil {
			slog.Error("saving the reply buffer failed", "slot", n+1, "err", err)
		}
	}
	s.followUp.OnCommand = func(v float32) {
		s.followUp.Set(v)
		if err := config.Set().Wake(n).FollowUp(int(v)); err != nil {
			slog.Error("saving the follow-up time failed", "slot", n+1, "err", err)
		}
	}
	s.followUps.OnCommand = func(v float32) {
		s.followUps.Set(v)
		if err := config.Set().Wake(n).FollowUps(int(v)); err != nil {
			slog.Error("saving the follow-ups in a row failed", "slot", n+1, "err", err)
		}
	}
	s.followUpTone.OnCommand = func(label string) {
		tone, ok := followUpToneFor(label)
		if !ok {
			slog.Warn("unknown follow-up tone", "slot", n+1, "value", label)
			return
		}
		s.followUpTone.Set(followUpToneLabel(tone))
		if err := config.Set().Wake(n).FollowUpTone(tone); err != nil {
			slog.Error("saving the follow-up tone failed", "slot", n+1, "err", err)
		}
	}
	s.maxListen.OnCommand = func(v float32) {
		s.maxListen.Set(v)
		if err := config.Set().Wake(n).MaxListen(int(v)); err != nil {
			slog.Error("saving the listening limit failed", "slot", n+1, "err", err)
		}
	}
	s.maxThink.OnCommand = func(v float32) {
		s.maxThink.Set(v)
		if err := config.Set().Wake(n).MaxThink(int(v)); err != nil {
			slog.Error("saving the thinking limit failed", "slot", n+1, "err", err)
		}
	}
	return s
}

// deliveries is how a reply can arrive, in the order it is offered.
func deliveries() []config.Delivery {
	return []config.Delivery{config.DeliveryWhole, config.DeliveryStream, config.DeliveryEarly}
}

// followUpToneFor is what the select's label means as a setting: Default is the wake word's own tone,
// which is stored as nothing, and every other label is the tone it names.
func followUpToneFor(label string) (config.Tone, bool) {
	if label == component.EffectDefault {
		return "", true
	}
	return config.ByLabel(speaker.WakeTones(), label)
}

// followUpToneLabel is what the select shows for a stored tone: Default for the empty one, which is
// the wake word's own.
func followUpToneLabel(tone config.Tone) string {
	if tone == "" {
		return component.EffectDefault
	}
	return tone.Label()
}

// SetThreshold sets slot n's wake word threshold as Home Assistant would, for the screen.
func (w *WakeWord) SetThreshold(n int, v float64) {
	if n >= 0 && n < len(w.slots) {
		w.slots[n].threshold.OnCommand(float32(v))
	}
}

// SetPlayingThreshold sets the threshold used while echo cancellation is active, for the screen.
func (w *WakeWord) SetPlayingThreshold(n int, v float64) {
	if n >= 0 && n < len(w.slots) {
		w.slots[n].playingThreshold.OnCommand(float32(v))
	}
}

// SyncThresholds republishes every slot's quiet, playing and room sound threshold entities from config
// so Home Assistant shows the value in use after a wake word change switches between word defaults.
func (w *WakeWord) SyncThresholds() {
	for i, s := range w.slots {
		saved := config.Get().Wake.Slot(i)
		s.threshold.Set(float32(saved.ThresholdAt()))
		s.playingThreshold.Set(float32(saved.PlayingThresholdAt()))
		s.roomThreshold.Set(float32(saved.RoomThresholdAt()))
	}
}

// SetTone sets slot n's wake word tone by its label as Home Assistant would, for the screen.
func (w *WakeWord) SetTone(n int, label string) {
	if n >= 0 && n < len(w.slots) {
		w.slots[n].tone.OnCommand(label)
	}
}

// SetFollowUp and SetFollowUps set slot n's follow-up time (seconds) and follow-ups in a row as Home
// Assistant would, for the setup page of a device that has no Home Assistant.
func (w *WakeWord) SetFollowUp(n, seconds int) {
	if n >= 0 && n < len(w.slots) {
		w.slots[n].followUp.OnCommand(float32(min(max(seconds, 0), 30)))
	}
}

func (w *WakeWord) SetFollowUps(n, count int) {
	if n >= 0 && n < len(w.slots) {
		w.slots[n].followUps.OnCommand(float32(min(max(count, 0), 10)))
	}
}

func (w *WakeWord) Name() string { return "wake word settings" }

func (w *WakeWord) Entities() []esphome.Entity {
	ents := []esphome.Entity{w.cancel}
	for _, s := range w.slots {
		ents = append(ents, s.wake, s.threshold, s.playingThreshold, s.roomThreshold, s.tone)
		// What the ring shows for each phase, where there is a ring to show it (#325).
		if led.HasRing {
			ents = append(ents, s.effect, s.thinking, s.replying)
		}
		ents = append(ents, s.delivery, s.buffer, s.followUp, s.followUps, s.followUpTone, s.maxListen, s.maxThink)
	}
	return ents
}

func (w *WakeWord) Restore(c config.Config) {
	for i, s := range w.slots {
		saved := c.Wake.Slot(i)
		s.threshold.Set(float32(saved.ThresholdAt()))
		s.playingThreshold.Set(float32(saved.PlayingThresholdAt()))
		s.roomThreshold.Set(float32(saved.RoomThresholdAt()))
		s.tone.Set(saved.Tone.Label())

		component.RestoreEffect(s.effect, saved.Effect, nil,
			func(v string) error { return config.Set().Wake(i).Effect(v) })
		component.RestoreOverride(s.thinking, saved.ThinkingEffect,
			func(v string) error { return config.Set().Wake(i).ThinkingEffect(v) })
		component.RestoreOverride(s.replying, saved.ReplyingEffect,
			func(v string) error { return config.Set().Wake(i).ReplyingEffect(v) })

		s.delivery.Set(saved.Delivery.Label())
		s.buffer.Set(float32(saved.Buffer))
		s.followUp.Set(float32(saved.FollowUp))
		s.followUps.Set(float32(saved.FollowUps))
		s.followUpTone.Set(followUpToneLabel(saved.FollowUpTone))
		s.maxListen.Set(float32(saved.MaxListen))
		s.maxThink.Set(float32(saved.MaxThink))
	}
	followTalker(nil)
	w.refreshLooks()
	slog.Info("restored", "what", "wake word settings", "slots", len(w.slots))
}

// followTalker keeps the microphones' finder listening while any wake word plays Toward Talker, so the
// arc points at whoever just said it whichever mix is chosen (mic.KeepFacing). It is called after a
// wake word's effect is saved, and hands back how that went.
func followTalker(err error) error {
	if !mic.HasDirection() {
		return err
	}
	on := false
	for _, s := range config.Get().Wake.Slots(Slots) {
		if s.Effect == led.EffectTalker || s.ThinkingEffect == led.EffectTalker || s.ReplyingEffect == led.EffectTalker {
			on = true
		}
	}
	mic.Get().KeepFacing("Toward Talker", on)
	return err
}
