package speaker

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// The sounds the device makes about itself, as opposed to anything it was asked to play.
//
// Direction carries the meaning — rising for on, falling for off — and a hold is two notes where a
// press is one, so they are told apart without looking.
const toneLevel = 0.3

// radarToneCeilingStep sets the Echo 2nd gen's (radar) tone ceiling: on its speaker no system tone,
// clip or ring goes out louder than a feedback tone (toneLevel) does at this step, 28, whatever the
// volume step and the sound's own level. A steady 0.3 FS tone at step 29 with Speaker EQ on can brown
// out the amplifier's supply and shut the unit off (#951), and the same tone at step 28 is the loudest
// that has not, so that is the ceiling: 1 dB under the level that failed on the untuned curve (-2 dB
// at 28, -1 dB at 29), and the level the sustained-output limiter holds steady sound to as well
// (top_limit.go). It is a fixed output level rather than a cut at the top steps: v1.6.73 halved tones
// at steps 29 and 30 only, which left a tap at 29 about 5 dB quieter than at 28. Now a sound rises
// with the volume until it reaches the ceiling and stays there, so a feedback tone is as it was up to
// step 28 and no louder at 29 and 30, and a louder sound (a timer at 0.6, an alarm at 0.9) reaches
// the ceiling some steps sooner. Music and speech are not held by it.
const radarToneCeilingStep = radarTopLimitStep - 1

// toneCeilingStep is the step whose feedback-tone level is this board's ceiling for system tones,
// clips and rings on the internal speaker (Player.toneCapAt), or 0 for no ceiling. Set by the Echo
// 2nd gen's paths (paths_dot.go), and a variable so tests can select the board directly.
var toneCeilingStep = func() int { return 0 }

var (
	ToneVolume = []Note{{Freq: 880, Ms: 80}}

	ToneMute     = []Note{{Freq: 880, Ms: 70}, {Freq: 587, Ms: 110}}
	ToneUnmute   = []Note{{Freq: 587, Ms: 70}, {Freq: 880, Ms: 110}}
	ToneMuteHold = []Note{{Freq: 587, Ms: 70}, {Freq: 440, Ms: 130}}

	// ToneTrouble falls twice and ends low, which no acknowledgement does. A request that cannot be
	// served has to sound different from one that was, or a failure is indistinguishable from the
	// device having ignored the person entirely.
	ToneTrouble = []Note{{Freq: 622, Ms: 90}, {Freq: 466, Ms: 90}, {Freq: 349, Ms: 180}}

	// ToneCancel is one short falling pair: the request was dropped, which is neither a failure nor
	// an answer.
	ToneCancel = []Note{{Freq: 698, Ms: 60}, {Freq: 466, Ms: 90}}

	// TonePairing and TonePairingOff are Bluetooth pairing mode asked for from a button: three notes,
	// so they are not mistaken for mute's two, rising for on and falling for off.
	TonePairing    = []Note{{Freq: 523, Ms: 70}, {Freq: 659, Ms: 70}, {Freq: 988, Ms: 140}}
	TonePairingOff = []Note{{Freq: 988, Ms: 70}, {Freq: 659, Ms: 70}, {Freq: 523, Ms: 140}}

	// ToneBTConnect and ToneBTDisconnect are a Bluetooth device (earbuds, a speaker, a phone)
	// connecting and going: two notes, a fifth apart and higher than mute's, rising for on and falling
	// for off.
	ToneBTConnect    = []Note{{Freq: 659, Ms: 70}, {Freq: 988, Ms: 110}}
	ToneBTDisconnect = []Note{{Freq: 988, Ms: 70}, {Freq: 659, Ms: 110}}

	// TonePaired is pairing mode having worked: the pairing chime's top note twice, ending higher.
	TonePaired = []Note{{Freq: 988, Ms: 90}, {Ms: 60}, {Freq: 1319, Ms: 200}}

	// ToneTimer is a timer that has finished. Three of the same note, because it repeats until
	// somebody stops it and a melody wears out faster than a beep does.
	ToneTimer = []Note{
		{Freq: 880, Ms: 160}, {Ms: 130},
		{Freq: 880, Ms: 160}, {Ms: 130},
		{Freq: 880, Ms: 160},
	}
)

// alarmSounds are what an alarm can ring with, in the order they are offered; the first is the
// default. Each is one round of the pattern, repeated while the alarm rings; a round longer than the
// time between rounds is let finish first (ring/bell.go). Home Assistant is the timer sound of the
// Home Assistant satellites, and Beeps the one TECHO5 timers always used.
var alarmSounds = []struct {
	name  string
	notes []Note
}{
	{"Home Assistant", []Note{ClipTimer.stockNote()}},
	{"Beeps", ToneTimer},
	{"Chimes", []Note{{Freq: 523, Ms: 90}, {Freq: 659, Ms: 90}, {Freq: 784, Ms: 90}, {Freq: 1047, Ms: 320}}},
	{"Bells", []Note{{Freq: 1319, Ms: 320}, {Ms: 80}, {Freq: 1047, Ms: 520}}},
	{"Gentle", []Note{{Freq: 587, Ms: 240}, {Ms: 140}, {Freq: 740, Ms: 360}}},
	{"Pulse", []Note{
		{Freq: 988, Ms: 70}, {Ms: 50}, {Freq: 988, Ms: 70}, {Ms: 50},
		{Freq: 988, Ms: 70}, {Ms: 50}, {Freq: 988, Ms: 70},
	}},
}

// OwnAlarmSound is the alarm sound that is a recording of the owner's own (ClipAlarm, sent from the setup
// page's Sounds of your own). Offered last; until there is a recording it rings with the first sound.
const OwnAlarmSound = "Your own"

// AlarmSounds lists the alarm sounds' names in the order they are offered.
func AlarmSounds() []string {
	names := make([]string, len(alarmSounds), len(alarmSounds)+1)
	for i, s := range alarmSounds {
		names[i] = s.name
	}
	return append(names, OwnAlarmSound)
}

// AlarmSound is one round of the named alarm sound; an unknown name is the first. The owner's own is
// read as it rings, so a recording sent after the choice was made is the one heard.
func AlarmSound(name string) []Note {
	if name == OwnAlarmSound {
		return ownOr(ClipAlarm, alarmSounds[0].notes)
	}
	for _, s := range alarmSounds {
		if s.name == name {
			return s.notes
		}
	}
	return alarmSounds[0].notes
}

// wakeTones is what a detection can sound like. They are told apart by shape rather than pitch, so
// two wake words set to different ones are distinguishable without knowing which is which.
var wakeTones = map[config.Tone][]Note{
	config.ToneHA:    {ClipWake.stockNote()},
	config.ToneNone:  nil,
	config.ToneChirp: {{Freq: 784, Ms: 60}, {Freq: 1175, Ms: 90}},
	config.ToneDing:  {{Freq: 1319, Ms: 200}},
	config.ToneRise:  {{Freq: 659, Ms: 55}, {Freq: 880, Ms: 55}, {Freq: 1319, Ms: 110}},
}

// WakeTone is what a slot set to t sounds like.
func WakeTone(t config.Tone) []Note { return wakeTones[t] }

// Length is how long notes take to sound, rests included.
func Length(notes []Note) time.Duration {
	var ms int
	for _, n := range notes {
		if n.Clip != nil {
			ms += n.Clip.Ms() // the owner's recording may have changed since the note was made
		} else {
			ms += n.Ms
		}
	}
	return time.Duration(ms) * time.Millisecond
}

// Audible is how long notes are loud enough to matter to the microphones: their length, except that a
// recording counts only until its fade (Clip.LoudMs). A turn holds its microphone back for this long
// while the wake sound plays, and Home Assistant's lasts nearly a second, most of it a quiet tail the
// echo canceller takes care of; holding for all of it lost the first words of every request.
//
// With no echo canceller running, nothing takes the fade out, and a speaker a few centimeters from the
// microphones is loud even 20 dB down: uncanceled counts until the fade is 30 dB down instead.
func Audible(notes []Note, uncanceled bool) time.Duration {
	var ms int
	for _, n := range notes {
		switch {
		case n.Clip != nil && uncanceled:
			ms += n.Clip.QuietMs()
		case n.Clip != nil:
			ms += n.Clip.LoudMs()
		default:
			ms += n.Ms
		}
	}
	return time.Duration(ms) * time.Millisecond
}

// WakeTones lists them in the order they are offered.
func WakeTones() []config.Tone {
	return []config.Tone{config.ToneHA, config.ToneNone, config.ToneChirp, config.ToneDing, config.ToneRise}
}

// FailureSound is what a request that could not be served sounds like: the owner's recording, or
// ToneTrouble.
func FailureSound() []Note { return ownOr(ClipFailure, ToneTrouble) }

// CancelSound is what a request dropped on purpose sounds like: the owner's recording, or ToneCancel.
func CancelSound() []Note { return ownOr(ClipCanceled, ToneCancel) }

// VolumeSound is the click a volume change makes, ButtonSound a button held, BTConnectSound a
// Bluetooth device connecting, and DropInSound the chime that comes before a Drop In: each the owner's
// recording where there is one, else its notes. ListenEndSound is silent unless there is one.
func VolumeSound() []Note    { return ownOr(ClipVolume, ToneVolume) }
func ButtonSound() []Note    { return ownOr(ClipButton, ToneMuteHold) }
func BTConnectSound() []Note { return ownOr(ClipBTConnect, ToneBTConnect) }
func ListenEndSound() []Note { return ownOr(ClipListenEnd, nil) }
func DropInSound() []Note {
	return ownOr(ClipDropIn, []Note{{Freq: 880, Ms: 160}, {Freq: 0, Ms: 70}, {Freq: 1100, Ms: 220}})
}

// ToneAnnounce is what an announcement arrives with: two notes rising, distinct from the alarm's.
var ToneAnnounce = []Note{{Freq: 659, Ms: 90}, {Freq: 988, Ms: 160}}

// AnnounceSound is the chime before an announcement: the owner's recording where there is one, else
// ToneAnnounce.
func AnnounceSound() []Note { return ownOr(ClipAnnounce, ToneAnnounce) }

func ownOr(c *Clip, notes []Note) []Note {
	if n, ok := c.ownNote(); ok {
		return []Note{n}
	}
	return notes
}

// TimerSound is one round of a finished timer: Home Assistant's, or the classic beeps.
func TimerSound() []Note {
	if config.Get().Speaker.ClassicSounds {
		return ToneTimer
	}
	return []Note{ClipTimer.Note()}
}

// MuteSound is what muting (on) or unmuting the microphones sounds like: Home Assistant's, or the
// classic pair of notes.
func MuteSound(on bool) []Note {
	classic := config.Get().Speaker.ClassicSounds
	switch {
	case classic && on:
		return ToneMute
	case classic:
		return ToneUnmute
	case on:
		return []Note{ClipMuteOn.Note()}
	}
	return []Note{ClipMuteOff.Note()}
}

// Chime plays a tone alongside whatever is playing rather than instead of it: pressing volume during
// a reply should beep and leave the reply alone.
func (d *Driver) Chime(notes []Note) {
	if d == nil || len(notes) == 0 {
		return
	}
	d.Interject(func(p *Player) { p.Chime(toneLevel, notes...) })
}
