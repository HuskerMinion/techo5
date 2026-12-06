package polarui

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

// transport sends the music playing here, or in the group followed, a play, pause or skip.
func transport(t media.Transport) {
	if home.Following() {
		go home.Get().FollowTransport(t)
		return
	}
	media.Get().Transport(t)
}

// do carries out what was tapped on the screen.
func (u *UI) do(c command) {
	u.mu.Lock()
	u.touched = time.Now()
	u.mu.Unlock()
	switch c.Type {
	case "touch":
		u.mu.Lock()
		on, pct := u.on, u.ceiling
		u.mu.Unlock()
		if !on {
			u.apply(true, pct, false)
		}
		u.stay()
	case "volume":
		media.Get().Set(int(min(max(c.Value, 0), 1)*media.VolumeSteps + 0.5))
	case "brightness":
		// Never to nothing: a black screen has no slider to come back with.
		u.apply(true, int(min(max(c.Value, 0.05), 1)*100+0.5), true)
	case "mic":
		mute.Get().Set(!c.On)
	case "talk":
		voice.Get().Action()
	case "timer_start":
		if c.Seconds > 0 {
			timer.Get().Start("", time.Duration(c.Seconds)*time.Second)
		}
	case "timer_pause":
		if err := timer.Get().Pause(c.ID); err != nil {
			slog.Warn("polar screen: the timer was not paused", "err", err)
		}
	case "timer_resume":
		if err := timer.Get().Resume(c.ID); err != nil {
			slog.Warn("polar screen: the timer was not resumed", "err", err)
		}
	case "timer_cancel":
		timer.Get().Cancel(c.ID)
	case "apps":
		u.open("apps")
	case "settings":
		u.openSettings()
	case "tap":
		if u.settingsUp() {
			security.KeepOpen()
			u.settingsTap(c)
		}
	case "ring_stop":
		u.mu.Lock()
		u.preview = time.Time{}
		u.mu.Unlock()
		ring.End()
	case "ring_snooze":
		// Accept snoozes what can be snoozed and stops the rest.
		ring.Accept()
	case "reminder_done":
		go remind.Get().Stop()
	case "seek":
		u.seek(c.Value)
	case "music_open":
		u.open("music")
	case "music_toggle":
		transport(media.TransportToggle)
	case "music_next":
		transport(media.TransportNext)
	case "music_previous":
		transport(media.TransportPrevious)
	case "music_end":
		u.endMusic()
	case "music_close", "weather_close":
		u.close()
	case "act":
		u.mu.Lock()
		act := u.actions[c.ID]
		u.mu.Unlock()
		if act != nil {
			u.stay()
			act(c.Text)
		}
	default:
		slog.Warn("polar screen: unknown command", "type", c.Type)
	}
}
