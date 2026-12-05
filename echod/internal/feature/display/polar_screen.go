//go:build !dot && !spot

package display

import (
	"bufio"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/doorbell"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// The Polar screen (polar-screen/ in the repository) is a second process that draws pages with Slint:
// the splash, the clock, the voice answer, timers, ringing, reminders, music, the weather and the
// settings. It connects here, and while nothing of the daemon's needs the panel it is lent the screen
// and takes the touchscreen. The rest (Wi-Fi setup, the PIN pad, calls, video and more, see
// polar-screen/README.md) is still drawn by the daemon, and so is every page when the other process is
// not there.
//
// Both ways the messages are JSON, one to a line.

const (
	polarSocket = "/run/techo5/polar.sock"
	// polarHideWait is how long the daemon waits for the other process to say it has stopped drawing
	// before it draws anyway.
	polarHideWait = 500 * time.Millisecond
	// polarFrame is how often the state is looked at while the panel is lent.
	polarFrame = 200 * time.Millisecond
)

type polarScreen struct {
	mu     sync.Mutex
	conn   net.Conn
	hidden chan struct{} // the other process stopped drawing
	// shown, sent and sentSettings are the display goroutine's alone.
	shown        bool
	sent         string
	sentSettings string
	sentPage     string
	// progress is how full the splash's bar is, also the display goroutine's.
	progress float64
}

type polarTimer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Left   int    `json:"left"`
	Active bool   `json:"active"`
}

type polarState struct {
	Type       string       `json:"type"`
	Show       bool         `json:"show"`
	Phase      string       `json:"phase"`
	Heard      string       `json:"heard"`
	Reply      string       `json:"reply"`
	Failed     bool         `json:"failed"`
	Volume     float64      `json:"volume"`     // 0 to 1
	Brightness float64      `json:"brightness"` // 0 to 1
	MicOn      bool         `json:"mic_on"`
	Timers     []polarTimer `json:"timers"`
	// SettingsOpen is whether the full settings are up; what they hold comes in messages of their
	// own (polar_settings.go).
	SettingsOpen bool `json:"settings_open"`
	// Boot is the splash being up, with Progress how full its bar is, 0 to 1.
	Boot     bool    `json:"boot"`
	Progress float64 `json:"progress"`
	// Lang is the screen's language, which the other process words itself in.
	Lang string `json:"lang"`
}

type polarCommand struct {
	Type    string  `json:"type"`
	Value   float64 `json:"value"`
	On      bool    `json:"on"`
	Seconds int     `json:"seconds"`
	ID      string  `json:"id"`

	// A tap on the full settings: where it landed (polarTap).
	Target string `json:"target"`
	Cat    int    `json:"cat"`
	Part   int    `json:"part"`
	Opt    int    `json:"opt"`
	Label  string `json:"label"`
}

// polarStart listens for the Polar screen.
func (d *Display) polarStart() {
	if err := os.Remove(polarSocket); err != nil && !os.IsNotExist(err) {
		slog.Warn("polar screen: removing the old socket failed", "err", err)
	}
	listener, err := net.Listen("unix", polarSocket)
	if err != nil {
		slog.Warn("polar screen: listening failed", "err", err)
		return
	}
	if err := os.Chmod(polarSocket, 0o600); err != nil {
		slog.Warn("polar screen: closing the socket to others failed", "err", err)
		listener.Close()
		return
	}
	safe.Go("polar screen", func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				slog.Warn("polar screen: accepting failed", "err", err)
				return
			}
			d.polarServe(conn)
		}
	})
}

// polarServe reads one connection's commands until it ends. One screen is served at a time.
func (d *Display) polarServe(conn net.Conn) {
	hidden := make(chan struct{}, 1)
	d.polar.mu.Lock()
	d.polar.conn, d.polar.hidden = conn, hidden
	d.polar.mu.Unlock()
	slog.Info("polar screen: connected")
	d.wake()

	defer func() {
		d.polar.mu.Lock()
		d.polar.conn, d.polar.hidden = nil, nil
		d.polar.mu.Unlock()
		close(hidden)
		conn.Close()
		slog.Info("polar screen: disconnected")
		d.wake()
	}()

	lines := bufio.NewScanner(conn)
	for lines.Scan() {
		var c polarCommand
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			slog.Warn("polar screen: unreadable command", "err", err)
			continue
		}
		if c.Type == "hidden" {
			select {
			case hidden <- struct{}{}:
			default:
			}
			continue
		}
		d.polarDo(c)
	}
}

func (d *Display) polarDo(c polarCommand) {
	switch c.Type {
	case "volume":
		media.Get().Set(int(min(max(c.Value, 0), 1)*media.VolumeSteps + 0.5))
	case "brightness":
		// Never to nothing: a black screen has no slider to come back with.
		d.apply(true, int(min(max(c.Value, 0.05), 1)*100+0.5), true)
	case "mic":
		mute.Get().Set(!c.On)
	case "talk":
		voice.Get().Action()
	case "timer_start":
		if c.Seconds > 0 {
			timer.Get().Start("", time.Duration(c.Seconds)*time.Second)
		}
	case "timer_cancel":
		timer.Get().Cancel(c.ID)
	case "settings":
		d.showSheet(true)
	case "tap":
		d.polarTap(c)
	case "ring_stop":
		ring.End()
	case "ring_snooze":
		// Accept snoozes what can be snoozed and stops the rest.
		ring.Accept()
	case "reminder_done":
		go remind.Get().Stop()
	case "music_toggle":
		transport(media.TransportToggle)
	case "music_next":
		transport(media.TransportNext)
	case "music_previous":
		transport(media.TransportPrevious)
	case "music_end":
		d.endMusic()
	case "weather_close":
		d.mu.Lock()
		d.weatherArmed, d.weatherUntil, d.radar = false, time.Time{}, false
		d.mu.Unlock()
	case "touch":
		d.mu.Lock()
		d.touchedAt = time.Now()
		d.mu.Unlock()
	default:
		slog.Warn("polar screen: unknown command", "type", c.Type)
		return
	}
	d.wake()
}

func (d *Display) polarConnected() bool {
	d.polar.mu.Lock()
	defer d.polar.mu.Unlock()
	return d.polar.conn != nil
}

// polarWanted is whether the panel can be lent: nothing of the daemon's own needs to be seen.
func (d *Display) polarWanted(now time.Time) bool {
	d.mu.Lock()
	busy := !d.on || d.wifiOpen || d.camtest != nil || d.qrscan != nil ||
		d.updateShown(now)
	d.mu.Unlock()
	if busy || d.panelActive() {
		return false
	}
	boardBusy := phone.Get().State().Phase != phone.Idle ||
		coverClosed() || d.firstRunActive() || doorbell.Get().AtDoor(now) || video.Get().State().Active()
	// The voice answer is the other screen's to show, so a turn is no reason to keep the panel.
	return panelPreemptReason(now, "idle", boardBusy) == ""
}

// polarTick runs early in every frame: it lends the panel or takes it back as needed, and while it
// is lent sends what changed. It reports whether the panel is lent.
func (d *Display) polarTick(now time.Time) bool {
	if d.dev == nil {
		return false
	}
	d.polar.mu.Lock()
	conn, hidden := d.polar.conn, d.polar.hidden
	d.polar.mu.Unlock()

	if conn == nil || !d.polarWanted(now) {
		if d.polar.shown {
			d.polarHide(conn, hidden)
		}
		return false
	}
	if !d.polar.shown {
		select {
		case <-hidden: // left over from an earlier hide
		default:
		}
		d.dev.Lend(true)
		d.polar.shown, d.polar.sent, d.polar.sentSettings, d.polar.sentPage = true, "", "", ""
		slog.Info("polar screen: panel lent")
	}
	line, err := json.Marshal(d.polarState(now))
	if err != nil {
		slog.Error("polar screen: encoding the state failed", "err", err)
		return true
	}
	if string(line) != d.polar.sent {
		d.polarSend(conn, line)
		d.polar.sent = string(line)
	}
	return true
}

func (d *Display) polarHide(conn net.Conn, hidden chan struct{}) {
	if conn != nil {
		d.polarSend(conn, []byte(`{"type":"state","show":false}`))
		select {
		case <-hidden:
		case <-time.After(polarHideWait):
			slog.Warn("polar screen: no answer to hide, drawing anyway")
		}
	}
	d.dev.Lend(false)
	d.polar.shown = false
	d.deckDrawn = ""
	slog.Info("polar screen: panel taken back")
}

// polarSend writes one line. A screen that does not read is dropped, never waited for.
func (d *Display) polarSend(conn net.Conn, line []byte) {
	err := conn.SetWriteDeadline(time.Now().Add(polarHideWait))
	if err == nil {
		_, err = conn.Write(append(line[:len(line):len(line)], '\n'))
	}
	if err != nil {
		slog.Warn("polar screen: sending failed", "err", err)
		conn.Close() // polarServe ends and forgets it
	}
}

func (d *Display) polarState(now time.Time) polarState {
	ceiling := d.ceilingOrDefault()
	d.mu.Lock()
	view, at, sheet, booting := d.view, d.viewAt, d.sheet, d.booting
	d.mu.Unlock()
	s := polarState{
		SettingsOpen: sheet,
		Boot:         booting,
		Progress:     d.polar.progress,
		Lang:         screenLang(),
		Type:         "state",
		Show:         true,
		Phase:        view.Phase,
		Volume:       float64(media.Get().Volume()) / media.VolumeSteps,
		Brightness:   float64(ceiling) / 100,
		MicOn:        true,
		Timers:       []polarTimer{},
	}
	if muted, err := mute.Get().Muted(); err == nil {
		s.MicOn = !muted
	}
	// An answer stays up for a while after the turn ends, as on the daemon's own page.
	lingering := view.Phase == "idle" && (view.Heard != "" || view.Reply != "" || view.Failed != "") && now.Sub(at) < linger()
	if lingering {
		s.Phase = "lingering"
		s.Failed = view.Failed != ""
	}
	if s.Phase != "idle" {
		s.Heard, s.Reply = view.Heard, view.Reply
	}
	for _, t := range timer.Get().List(now) {
		if t.Silent {
			continue
		}
		s.Timers = append(s.Timers, polarTimer{ID: t.ID, Name: t.Name, Left: int(t.Left.Round(time.Second).Seconds()), Active: t.Active})
	}
	return s
}
