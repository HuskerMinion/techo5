package speaker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The 2nd gen Show 5 (cronos) on TECHO5's 6.18 kernel: the MAX98396 speaker amplifier is set by the daemon,
// not by Amazon's HAL, and its power-on defaults are loud (Digital Volume 0 dB, Speaker Volume +15 dB).
// Before any audio is fed the daemon writes the levels below and reads every one back; if one differs, or the
// card has no MAX98396 controls, the TAS5805M setup is tried (cronosTASSet); with neither, nothing plays.
// On close the MAX98396 goes back to its minimum; a TAS5805M board stays at the driver's level (0 dB plus the saved
// speaker gain), as on 4.9. (NOTES-CRONOS-SPEAKER.md, S3-S5.)
//
// The operating levels are 4.9's own (Amazon's driver: safe mode off, Digital 0 dB, Speaker +15 dB), so a
// volume step sounds the same on both kernels. With safe mode ON the chip plays at a fixed -18 dB and ignores
// both volume controls (datasheet p.53); desk unit S5 2026-12-13 measured Speaker 0->11 as +11.0 dB, Digital
// 67->87 as +10.0 dB, and 4.9's levels as +32.8 dB over safe mode on. Owner go 2026-12-13.
//
// "Digital Volume" is the ALSA control, which the driver declares INVERTED against register R2090: control
// 0 is -63.5 dB, control 127 is 0 dB (the loudest); dB = -63.5 + 0.5 * control.

const (
	// cronosAmpDigital is the operating digital level: 0 dB, as on 4.9. It is also the cap.
	cronosAmpDigital = 127
	// cronosAmpSpeaker is the operating analog gain: control 11 = SPK_GAIN_MAX 0x0B = +15 dB, as on 4.9.
	cronosAmpSpeaker = 11
	// cronosAmpQuiet is the digital level left on close and before setup: control 0, register 0x7F (mute).
	cronosAmpQuiet = 0
	// cronosAmpPoll is how often the levels are read back while the player runs (cronosAmpWatch).
	cronosAmpPoll = time.Second
)

// errAmpUnsupported is a mainline cronos card without the MAX98396's controls (cronosAmpSet), or without either
// supported amplifier (cronosTASSet). The 2nd gen Show 5 ships with one or the other.
var errAmpUnsupported = errors.New("speaker: no MAX98396 or TAS5805M controls on this card (amplifier not supported on 6.18)")

// ampMixer is what the amplifier setup needs from a mixer.
type ampMixer interface {
	Find(name string) (alsa.Control, error)
	Get(c alsa.Control) ([]uint32, error)
	Set(c alsa.Control, v uint32) error
}

// cronosAmpLevels is the full set written, in order, for an operating level of digital (a control value).
// cronosAmpSet first puts Digital Volume at its minimum, so the gain and safe mode change at -63.5 dB and the
// digital level comes last: no state on the way is louder than the end state. The "Ramp" switches are the
// *_BYPASS bits: 1 = no volume ramp, as the trial init sets them.
func cronosAmpLevels(digital uint32) []struct {
	name string
	v    uint32
} {
	return []struct {
		name string
		v    uint32
	}{
		{"Ramp Up Switch", 1},
		{"Ramp Down Switch", 1},
		{"Speaker Volume", cronosAmpSpeaker},
		{"Safe Mode Switch", 0},
		{"Digital Volume", digital},
	}
}

// cronosAmpSet writes the levels for digital and reads each one back. Any missing control, failed write or
// differing value is an error; the caller then keeps the speaker silent.
func cronosAmpSet(m ampMixer, digital uint32) error {
	if digital > cronosAmpDigital {
		return fmt.Errorf("speaker: amplifier level %d above the cap %d", digital, cronosAmpDigital)
	}
	if _, err := m.Find("Safe Mode Switch"); err != nil {
		if errors.Is(err, alsa.ErrNoControl) {
			return errAmpUnsupported
		}
		// The card's control list could not be read: not a verdict on the board, so the caller retries.
		return fmt.Errorf("speaker: amplifier controls: %w", err)
	}
	c, err := m.Find("Digital Volume")
	if err != nil {
		return fmt.Errorf("speaker: amplifier control %q: %w", "Digital Volume", err)
	}
	if err := m.Set(c, cronosAmpQuiet); err != nil {
		return fmt.Errorf("speaker: writing %q: %w", "Digital Volume", err)
	}
	if got, err := m.Get(c); err != nil || len(got) == 0 || got[0] != cronosAmpQuiet {
		return fmt.Errorf("speaker: Digital Volume reads %v (%v), not %d, before the gain is set", got, err, cronosAmpQuiet)
	}
	for _, l := range cronosAmpLevels(digital) {
		c, err := m.Find(l.name)
		if err != nil {
			return fmt.Errorf("speaker: amplifier control %q: %w", l.name, err)
		}
		if err := m.Set(c, l.v); err != nil {
			return fmt.Errorf("speaker: writing %q: %w", l.name, err)
		}
		got, err := m.Get(c)
		if err != nil {
			return fmt.Errorf("speaker: reading %q back: %w", l.name, err)
		}
		if len(got) == 0 {
			return fmt.Errorf("speaker: %q read back no values", l.name) // nothing read is nothing checked
		}
		for i, g := range got {
			if g != l.v {
				return fmt.Errorf("speaker: %q value %d reads %d, not %d", l.name, i, g, l.v)
			}
		}
	}
	return nil
}

// cronosTASSet is the 6.18 setup of a cronos with the TAS5805M instead of the MAX98396 (techo5#1134). The 6.18
// tas5805m driver loads its own profile (cronos-mono, -10.5 dB analog) and plays at its digital default, 110 =
// 0 dB, the same level 4.9 starts at. The daemon only checks the control has the TAS5805M's scale (gainControlOn:
// 110 is 0 dB, 1 dB steps), writes 0 dB and reads it back; the saved speaker gain is applied on top afterwards
// (applySpeakerGain), as on 4.9. A card with neither amplifier is errAmpUnsupported; a mixer
// that could not be read says nothing about the board, so that error goes back for a retry.
func cronosTASSet(m ampMixer) error {
	c, err := gainControlOn(m)
	if ok, sure := gainAnswer(err); !ok {
		if sure {
			return errAmpUnsupported
		}
		return fmt.Errorf("speaker: amplifier controls: %w", err)
	}
	if err := m.Set(c, gainUnity); err != nil {
		return fmt.Errorf("speaker: writing %q: %w", gainControl, err)
	}
	got, err := m.Get(c)
	if err != nil || len(got) == 0 || got[0] != gainUnity {
		return fmt.Errorf("speaker: %q reads %v (%v), not %d", gainControl, got, err, gainUnity)
	}
	return nil
}

// cronosAmpCheck reads every level back without writing. An error names the first that differs from the set
// for digital, or that cannot be read.
func cronosAmpCheck(m ampMixer, digital uint32) error {
	for _, l := range cronosAmpLevels(digital) {
		c, err := m.Find(l.name)
		if err != nil {
			return fmt.Errorf("speaker: amplifier control %q: %w", l.name, err)
		}
		got, err := m.Get(c)
		if err != nil {
			return fmt.Errorf("speaker: reading %q back: %w", l.name, err)
		}
		if len(got) == 0 {
			return fmt.Errorf("speaker: %q read back no values", l.name) // nothing read is nothing checked
		}
		for i, g := range got {
			if g != l.v {
				return fmt.Errorf("speaker: %q value %d reads %d, not %d", l.name, i, g, l.v)
			}
		}
	}
	return nil
}

// cronosAmpWatch reads the levels back every poll for as long as ctx lives. A chip reset without the
// driver's register cache sync (a re-probe, a card rebind) would put the loud power-on defaults under a
// running player; when anything differs, the amplifier goes to its minimum at once and the error is sent on
// fault (once), so Run ends and the service restarts the player, which sets the levels again.
func cronosAmpWatch(ctx context.Context, m ampMixer, digital uint32, poll time.Duration, fault chan<- error) {
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := cronosAmpCheck(m, digital); err != nil {
			if ctx.Err() != nil {
				// Run ended during the read, and Close may already have set the minimum: not a fault.
				return
			}
			qerr := cronosAmpQuietNow(m)
			slog.Error("speaker: amplifier levels changed under playback; set to its minimum, restarting the player",
				"err", err, "quiet_err", qerr)
			select {
			case fault <- err:
			default:
			}
			return
		}
	}
}

// cronosAmpQuietNow puts the amplifier at its quietest for safety: Digital Volume to its minimum first, then
// the analog gain, each read back, and it keeps going past a failed step so one failure does not leave the
// rest where a chip reset put them. Safe mode comes last and depends on those two: it is a FIXED -18 dB that
// ignores both levels (datasheet p.53), so it is switched off when both read back at their minimum (the true
// minimum), and switched on when either did not (then it is the only cap left). The ramp bits are left as
// they are. A card without the MAX98396's controls is left alone.
func cronosAmpQuietNow(m ampMixer) error {
	if _, err := m.Find("Safe Mode Switch"); errors.Is(err, alsa.ErrNoControl) {
		return errAmpUnsupported
	}
	var errs []error
	low := true
	for _, l := range []struct {
		name string
		v    uint32
	}{
		{"Digital Volume", cronosAmpQuiet},
		{"Speaker Volume", 0},
	} {
		c, err := m.Find(l.name)
		if err == nil {
			err = m.Set(c, l.v)
		}
		if err == nil {
			if got, gerr := m.Get(c); gerr != nil || len(got) == 0 || got[0] != l.v {
				err = fmt.Errorf("reads %v (%v)", got, gerr)
			}
		}
		if err != nil {
			low = false
			errs = append(errs, fmt.Errorf("speaker: quieting %q: %w", l.name, err))
		}
	}
	safe := uint32(0)
	if !low {
		safe = 1
	}
	c, err := m.Find("Safe Mode Switch")
	if err == nil {
		err = m.Set(c, safe)
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("speaker: quieting %q to %d: %w", "Safe Mode Switch", safe, err))
	}
	return errors.Join(errs...)
}
