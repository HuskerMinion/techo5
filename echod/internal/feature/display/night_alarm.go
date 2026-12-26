//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// Night clock shows the next alarm (#619): an Echo Show 5 or Show 8 is the one on a bedside table, so its
// night clock says, under the time, when the next alarm will ring - "Alarm 7:30 AM", with the day
// as well when it is not today or tomorrow - without anybody leaving the night light to look. It is the
// clock's next alarm that rings (alarm.View's NextAlarm, the day clock's Next without the reminders):
// the device's alarms and the Home Assistant ones it follows, whichever comes first, over their weekdays
// and around an occurrence left out. It is drawn in a dimmer shade of the night red, and with no alarm on
// it is not there at all. It is bold and half as large again as the date's words, so it reads from
// the pillow (#646). On unless turned off. The Skylight hangs on a wall and a Panel is a tablet, so they do
// not offer it; the Spot has its own (night_alarm_spot.go). The setting and the words are next_alarm.go's.

// nightAlarmHere is whether this device offers the next alarm on its night clock: every Echo Show 5 and
// Show 8 board, either generation of each (the 2nd gen Show 8 on either kernel). A variable so a test
// can say which device it is.
var nightAlarmHere = func() bool { return layout.Show5() || layout.Show8() }

// nightAlarmName is the setting's name in Home Assistant.
const nightAlarmName = "Night clock shows the next alarm"

// nightAlarmRow is the setting being one of the night clock's rows in the settings.
const nightAlarmRow = true

// nightAlarmLine is what the night clock of s says of the next alarm, or "" for nothing: the setting
// off, no alarm on, or a notification over the clock, which is then the one thing on it. A reminder is
// not counted (View's NextAlarm, not its Next): it is said, not rung, and "Alarm 9:00 AM" by the bed for
// one would be wrong. A snooze is, since it rings.
func nightAlarmLine(s scene) string {
	if !s.nightAlarm || s.showNotification {
		return ""
	}
	return nightAlarmText(s.alarms.NextAlarm, s.now, screenLang())
}

// nightAlarmInk is the line's red: three quarters of the night clock's, so it reads as the time's
// footnote and nothing on the night clock is brighter than the night red (nightTone).
var nightAlarmInk = nightTone(color.RGBA{0xc0, 0xc0, 0xc0, 0xff})

// The line stands under the time all night, and the Echo Show 5 2nd gen's panel keeps a shadow of what
// stands still for an hour (#560, clock_drift.go). The night clock itself does not move, so the line
// wanders on its own, a pixel a minute at most each way, across out to nightAlarmAcross either side and
// down to nightAlarmDown, both scaled to the screen. On the Show 5 that is back every 48 minutes across
// and every 16 down, so the path repeats every 48 minutes; on the Show 8, drawn a third larger, every 64
// and 20, repeating every 320. Either way it runs on through midnight without a jump. The path is the
// time of day on the clock, so a frame is the same for the same time, previews and all.
const (
	nightAlarmAcross = 12
	nightAlarmDown   = 4
	// nightAlarmFoot is the clear space, before scaling, under the line at the screen's foot.
	nightAlarmFoot = 16
)

// nightAlarmDrift is how far from its place the line is at now. The reach is scaled and the step is not,
// so a larger screen takes longer over the path rather than stepping two pixels at a time.
func (r *renderer) nightAlarmDrift(now time.Time) image.Point {
	m := now.Hour()*60 + now.Minute()
	return image.Pt(sway(m, r.s(nightAlarmAcross)), abs(sway(m, r.s(nightAlarmDown))))
}

// nightAlarmBand is how much of the screen's height the line takes under the clock: the words, the
// room they drift down into and the space under them. The clock keeps clear of it as it does of the
// Next up foot (nightInfoReserve), and the band sits above that foot.
func (r *renderer) nightAlarmBand() int {
	return r.nightAlarmFace.Metrics().Height.Ceil() + r.s(nightAlarmDown) + r.s(nightAlarmFoot)
}

// nightAlarmOver draws the line in band, centered across the screen and moved by its drift.
func (r *renderer) nightAlarmOver(s scene, line string, band image.Rectangle) {
	if line == "" || band.Empty() {
		return
	}
	line = r.clipTo(r.nightAlarmFace, line, r.w-2*r.margin-2*r.s(nightAlarmAcross))
	d := r.nightAlarmDrift(s.now)
	x := (r.w-r.width(r.nightAlarmFace, line))/2 + d.X
	base := band.Min.Y + r.nightAlarmFace.Metrics().Ascent.Ceil() + d.Y
	r.text(r.nightAlarmFace, line, x, base, nightAlarmInk)
}
