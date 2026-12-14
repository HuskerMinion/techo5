//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The panel's own size, so a preview is what the device draws rather than something like it.
const (
	showWide = 960
	showHigh = 480

	// The Echo Show 8's panel, which draws the same layout scaled.
	show8Wide = 1280
	show8High = 800

	// The Skylight Calendar 15's panel: twice the Show 5's width, 16:9.
	skylightWide = 1920
	skylightHigh = 1080
)

// Every scene draws without panicking; with SHOW_PREVIEW set to a directory, each is written there
// as a PNG to look at. The Spot has had this since its screen was built (render_spot_test.go); the
// Show never did, so a change to its layout was argued about in words.
func TestShowScenesDraw(t *testing.T) {
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°"}
	var week []hass.Day
	for i, c := range []string{"partlycloudy", "rainy", "lightning-rainy", "sunny", "snowy", "cloudy"} {
		week = append(week, hass.Day{When: at.AddDate(0, 0, i), Condition: c, High: float64(78 - 3*i), Low: float64(55 - 2*i), Rain: 10 * i})
	}

	scenes := map[string]scene{
		"clock":              {now: at, phase: "idle", weather: sky},
		"clock-sunny":        {now: at, phase: "idle", weather: home.Weather{Condition: "sunny", Temp: "88°"}},
		"clock-rainy":        {now: at, phase: "idle", weather: home.Weather{Condition: "rainy", Temp: "54°"}},
		"clock-night":        {now: at, phase: "idle", weather: home.Weather{Condition: "clear-night", Temp: "58°"}},
		"clock-partly-night": {now: at, phase: "idle", weather: home.Weather{Condition: home.PartlyCloudyNight, Temp: "58°"}},
		"clock-no-weather":   {now: at, phase: "idle"},
		"clock-call-button":  {now: at, phase: "idle", weather: sky, callButton: true},
		"drawer-call": {now: at, phase: "idle", weather: sky, showDrawer: true, drawerTab: drawerCall, demo: true,
			callees: []phone.Callee{{Name: "a", Device: true}, {Name: "b", Device: true}, {Name: "c", Device: true},
				{Name: "d", Number: "15551234567"}, {Name: "e", Number: "106"}}},
		"drawer-call-empty": {now: at, phase: "idle", weather: sky, showDrawer: true, drawerTab: drawerCall},
		// The drawer over the dashboard: the page stays behind it, not the clock.
		"dashboard-drawer-call": {now: at, phase: "idle", weather: sky, showDash: true, dashMode: config.DashboardDrawn, drawn: fourControls(),
			showDrawer: true, drawerTab: drawerCall, demo: true,
			callees: []phone.Callee{{Name: "a", Device: true}, {Name: "b", Device: true}, {Name: "c", Device: true},
				{Name: "d", Number: "15551234567"}, {Name: "e", Number: "106"}}},
		"nowplaying": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Now: "KXYZ 101.1", Title: "Take It Easy", Artist: "Eagles"}},
		// Words in a script none of the screen's fonts has: boxes, unless a font of one's own has it.
		"nowplaying-korean": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Now: "Music Assistant", Title: "밤편지", Artist: "아이유", Music: true}},
		// Music Assistant's track, carried over Sendspin: named, with the three buttons.
		"nowplaying-music-assistant": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true}},
		// A Music Assistant player that takes shuffle and repeat: Shuffle at the left end of the row and
		// Repeat at the right, dim while off and lit while on, with a 1 for repeat-one.
		"nowplaying-modes-off": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true,
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Repeat: "off"}}},
		"nowplaying-modes-on": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true,
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Shuffle: true, Repeat: "one"}}},
		"nowplaying-modes-library": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, libraryWord: "Library", queue: true,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true,
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Shuffle: true, Repeat: "one"}}},
		"nowplaying-modern-modes-off": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover(),
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Repeat: "off"}}},
		"nowplaying-modern-modes-on": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover(),
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Shuffle: true, Repeat: "one"}}},
		// Live Music Assistant radio with a song and artist: the station joins the source line.
		"nowplaying-music-assistant-radio": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant  ·  YES 933", Title: "Take It Easy", Artist: "Eagles", Music: true}},
		// With Music Assistant set up: the Library button at the right end of the foot, back to the library.
		"nowplaying-library": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, libraryWord: "Library", queue: true,
			bt:    btaudio.State{Connected: "Phone"},
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true}},
		"nowplaying-modern-library": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky, libraryWord: "Bibliothèque", queue: true,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}},
		// An audiobook from the library: back and forward 30 seconds, and its speed beside the Library button.
		"nowplaying-book": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, libraryWord: "Library", queue: true, spoken: true, speed: 1.25,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Northern Lights", Artist: "Ann Author"}},
		"nowplaying-modern-book": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky, libraryWord: "Library", queue: true,
			spoken: true, speed: 1,
			radio:         home.Radio{Now: "Music Assistant", Title: "Northern Lights", Artist: "Ann Author", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 1500 * time.Second, Dur: 3600 * time.Second, Rate: 1}},
		// A song Music Assistant can move through: back 15 and forward 30 seconds, above the Library button on
		// the classic page and under the three buttons on the modern one.
		"nowplaying-seek": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, libraryWord: "Library", queue: true, seek: true,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true}},
		"nowplaying-modern-seek": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky, libraryWord: "Library", queue: true, seek: true,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}},
		// How far into the song it is, on the classic page: beside the label, with the time each side.
		// Spotify's only shows; Music Assistant's is one to seek on, here with a finger choosing a place
		// on it (the knob, and the time it would go to). The modern page's the same way.
		"nowplaying-position": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio:         home.Radio{Playing: true, Now: "Spotify", Title: "Take It Easy", Artist: "Eagles", Music: true},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}},
		// A phone over Bluetooth that names its song over AVRCP (#792): the song under the phone's name,
		// with how far into it the phone is, a bar only to show. One that names nothing has its name alone.
		"nowplaying-bluetooth": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio:         home.Radio{Playing: true, Now: media.BluetoothPrefix + "Redmi 12", Title: "Take It Easy", Artist: "Eagles", Album: "Eagles", Music: true},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}},
		"nowplaying-modern-bluetooth": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio:         home.Radio{Playing: true, Now: media.BluetoothPrefix + "Redmi 12", Title: "Take It Easy", Artist: "Eagles", Album: "Eagles", Music: true},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}},
		"nowplaying-bluetooth-unnamed": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: media.BluetoothPrefix + "Redmi 12", Music: true}},
		"nowplaying-seekbar": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, libraryWord: "Library", queue: true, seek: true,
			radio:         home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1},
			musicSeek:     seekView{route: seekMusic, dur: 222 * time.Second, shown: true, to: 160 * time.Second}},
		"nowplaying-modern-seekbar": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky, libraryWord: "Library", queue: true, seek: true,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1},
			musicSeek:     seekView{route: seekMusic, dur: 222 * time.Second, shown: true, to: 160 * time.Second}},
		"nowplaying-music-assistant-paused": {now: at, phase: "idle", nowPlaying: true, paused: true, weather: sky,
			radio: home.Radio{Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true}},
		// A station tapped and not playing yet: the page is up at once and says so.
		"nowplaying-starting":        {now: at, phase: "idle", nowPlaying: true, weather: sky, radio: home.Radio{Chosen: "KXYZ 101.1"}},
		"nowplaying-modern-starting": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, weather: sky, radio: home.Radio{Chosen: "KXYZ 101.1"}},
		"nowplaying-modern": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}},
		"nowplaying-modern-paused": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, paused: true, weather: sky,
			radio: home.Radio{Now: "AirPlay", Title: "A Very Long Track Title That Wraps Across the Screen", Artist: "The Glass Hours"}},
		// Running timers on Now Playing: soonest chip first and slightly larger, stacking below it
		// and capping with "+N more" when more timers are running than fit.
		"nowplaying-timer": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio:  home.Radio{Playing: true, Now: "Music Assistant", Title: "Take It Easy", Artist: "Eagles", Music: true},
			timers: []timer.Countdown{{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true}}},
		"nowplaying-timers": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Take It Easy", Artist: "Eagles", Music: true},
			timers: []timer.Countdown{
				{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
				{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
			}},
		"nowplaying-timers-many": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Take It Easy", Artist: "Eagles", Music: true},
			timers: []timer.Countdown{
				{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
				{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
				{Name: "Bread", Total: 45 * time.Minute, Left: 32 * time.Minute, Active: true},
				{Name: "Laundry", Total: 60 * time.Minute, Left: 48 * time.Minute, Active: true},
			}},
		"nowplaying-modern-timer": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1},
			timers:        []timer.Countdown{{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true}}},
		"nowplaying-modern-timers": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1},
			timers: []timer.Countdown{
				{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
				{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
				{Name: "Bread", Total: 45 * time.Minute, Left: 32 * time.Minute, Active: true},
			}},
		"weather":              {now: at, phase: "idle", weather: sky, forecast: week, showWeather: true},
		"weather-rain":         {now: at, phase: "idle", weather: home.Weather{Condition: "rainy", Temp: "54°"}, forecast: week, showWeather: true, sky: fxRain},
		"weather-pouring":      {now: at, phase: "idle", weather: home.Weather{Condition: "pouring", Temp: "54°"}, forecast: week, showWeather: true, sky: fxPour},
		"weather-snow":         {now: at, phase: "idle", weather: home.Weather{Condition: "snowy", Temp: "28°"}, forecast: week, showWeather: true, sky: fxSnow},
		"weather-storm":        {now: at, phase: "idle", weather: home.Weather{Condition: "lightning-rainy", Temp: "68°"}, forecast: week, showWeather: true, sky: fxStorm},
		"weather-fog":          {now: at, phase: "idle", weather: home.Weather{Condition: "fog", Temp: "48°"}, forecast: week, showWeather: true, sky: fxFog},
		"weather-partly-night": {now: at, phase: "idle", weather: home.Weather{Condition: home.PartlyCloudyNight, Temp: "58°"}, forecast: week, showWeather: true},
		"weather-clear-night":  {now: at, phase: "idle", weather: home.Weather{Condition: "clear-night", Temp: "58°"}, forecast: week, showWeather: true},
		"setup-ask":            {now: at, phase: "idle", weather: sky, setupAsking: true},
		// Another device offering its house word (#786): the code to compare, and the same two answers.
		"house-word-ask": {now: at, phase: "idle", weather: sky, setupAsking: true,
			join: houseword.Ask{ID: "1", From: "Kitchen", Address: "192.0.2.7", Code: "042 917"}},
		// An offer whose sender is not where the device of that name is on the network.
		"house-word-elsewhere": {now: at, phase: "idle", weather: sky, setupAsking: true,
			join: houseword.Ask{ID: "1", From: "Kitchen", Address: "192.0.2.99", Code: "042 917", Elsewhere: true}},
		// An offer whose name two devices on the network answer to.
		"house-word-doubled": {now: at, phase: "idle", weather: sky, setupAsking: true,
			join: houseword.Ask{ID: "1", From: "Kitchen", Address: "192.0.2.7", Code: "042 917", Elsewhere: true, Doubled: true}},
		// Record wake word: asked for on the setup page, a take to say now, and one not heard and asked again.
		"record-word-armed": {now: at, phase: "idle", weather: sky, setupAsking: true,
			takes: takes.Card{ID: 2, Phase: takes.Armed, Run: true, Take: 1, Of: 20, Gap: 3 * time.Second}},
		"record-word-take": {now: at, phase: "idle", weather: sky, setupAsking: true,
			takes: takes.Card{ID: 2, Phase: takes.Recording, Run: true, Take: 7, Of: 20, Gap: 3 * time.Second, Listening: true}},
		"record-word-again": {now: at, phase: "idle", weather: sky, setupAsking: true,
			takes: takes.Card{ID: 2, Phase: takes.Recording, Run: true, Take: 7, Of: 20, Gap: 3 * time.Second, Missed: true}},
		"announcement": {now: at, phase: "idle", weather: sky, showAnnouncement: true,
			announcement: announce.Message{From: "Kitchen", Text: "dinner is ready"}},
		"announcement-voice": {now: at, phase: "idle", weather: sky, showAnnouncement: true,
			announcement: announce.Message{From: "Laundry Room"}},
		// A long room name with words as well. The words used to start at a fixed offset from the
		// edge, so a name wider than that was drawn straight through by them.
		"announcement-long": {now: at, phase: "idle", weather: sky, showAnnouncement: true,
			announcement: announce.Message{From: "Laundry Room", Text: "the washing is finished"}},
		// As long as an automation is allowed to send, to see where it stops.
		"announcement-longest": {now: at, phase: "idle", weather: sky, showAnnouncement: true,
			announcement: announce.Message{From: "Laundry Room",
				Text: "the washing machine has finished its cycle and the door is unlocked now"}},
		"announce-recording": {now: at, phase: "idle", weather: sky, announceRecording: true, announcePeers: 3},
		"notification": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Washer", Icon: "mdi:washing-machine",
				Message: "The washing machine is done"}},
		// The device's own notes (home/hint.go): a station Home Assistant never started, the star refused.
		"notification-radio-hint": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Radio", Message: home.HintText(home.NoStartHint), Own: true}},
		"notification-favorite-hint": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Favorites", Message: home.HintText(home.FavoriteHint), Own: true}},
		"notification-no-title": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Message: "The washing machine is done"}},
		"notification-unknown-icon": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Washer", Icon: "mdi:no-such-icon", Message: "Done"}},
		"notification-longest": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "A title that runs on and on past the card's edge",
				Message: "Move the washing to the dryer, then put the towels on the rack by the back door and the " +
					"sheets on the line, and fold what is already dry before the rain comes in this afternoon"}},
		// An event's pop-up over the clock: its title on one line, long ones cut short, and an all-day one.
		"popup": {now: at, phase: "idle", weather: sky, popup: &hass.Event{Calendar: "calendar.family",
			Summary: "Dentist", Start: at.Add(15 * time.Minute), End: at.Add(75 * time.Minute)}},
		"popup-longest": {now: at, phase: "idle", weather: sky, popup: &hass.Event{Calendar: "calendar.family",
			Summary: "Parent-teacher conferences for the whole middle school, rooms 12 through 40",
			Start:   at.Add(3 * time.Hour), End: at.Add(4 * time.Hour)}},
		"popup-all-day": {now: at, phase: "idle", weather: sky, popup: &hass.Event{Summary: "Trash day", AllDay: true,
			Start: at, End: at.Add(24 * time.Hour)}},
		// The update dialog over the clock, part-way through its download.
		"update-dialog": {now: at, phase: "idle", weather: sky, updateActive: true, updatePhase: "downloading",
			updateProgress: 0.42, updateTarget: "1.6.35"},
		"notification-under-reminder": {now: at, phase: "idle", weather: sky, showReminder: true,
			reminder: remind.Reminder{Label: "Take the trash out"}, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Message: "hidden under the reminder"}},
		"camera-captioned": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door",
			Name: "Front door", Until: at.Add(30 * time.Second), Frame: image.NewRGBA(image.Rect(0, 0, 853, 480)),
			Caption: &home.Caption{ID: "1", Title: "Doorbell", Message: "Someone is at the front door"}}},
		"camera-wordless": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door",
			Name: "Front door", Until: at.Add(30 * time.Second), Frame: image.NewRGBA(image.Rect(0, 0, 853, 480)),
			Caption: &home.Caption{ID: "1"}}},
		"camera-captioned-no-title": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "/local/a.png",
			Name: "Notification", Until: at.Add(30 * time.Second), Error: "hass: GET /local/a.png: 404 Not Found",
			Caption: &home.Caption{ID: "1", Message: "The picture could not be fetched"}}},
		"reminder": {now: at, phase: "idle", weather: sky, showReminder: true,
			reminder: remind.Reminder{Label: "Take the medication"}},
		"reminder-from-elsewhere": {now: at, phase: "idle", weather: sky, showReminder: true, reminderFrom: "Kitchen",
			reminder: remind.Reminder{Label: "Check the boiling eggs — they've been on for 10 minutes now"}},
		// Longer than three lines, to see the ellipsis rather than a sentence that stops.
		"reminder-longest": {now: at, phase: "idle", weather: sky, showReminder: true, reminderFrom: "Laundry Room",
			reminder: remind.Reminder{Label: "Move the washing to the dryer, then put the towels on the rack by the back door " +
				"so they are dry by the time everybody is back from the pool this afternoon"}},
		"reminder-and-announcement": {now: at, phase: "idle", weather: sky, showReminder: true,
			reminder:         remind.Reminder{Label: "Take the trash out"},
			showAnnouncement: true, announcement: announce.Message{From: "Kitchen", Text: "dinner is ready"}},
		"announce-drawer": {now: at, phase: "idle", weather: sky, showDrawer: true,
			drawerTab: drawerAnnounce, announceReady: true, announcePeers: 3},
		// The three pages that put two large answers at the foot of the screen. They are the only
		// thing on those pages somebody has to press, so how they look is worth a picture.
		"ringing-alarm": {now: at, phase: "idle",
			ring: ringState{alarm: &alarm.Ring{Label: "Wake up"}, snoozable: true}, snooze: 9},
		"ringing-timer": {now: at, phase: "idle", ring: ringState{timer: "Pasta"}},
		// Silenced by a button press and waiting to be told what that meant. It looks like a ring
		// that stopped and is not one, so the page has to say so.
		"ringing-silenced": {now: at, phase: "idle", snooze: 9,
			ring: ringState{alarm: &alarm.Ring{Label: "Wake up"}, snoozable: true, silenced: true}},
		"ringing-silenced-timer": {now: at, phase: "idle", snooze: 9,
			ring: ringState{timer: "Pasta", silenced: true}},
		// Muted, on the pages the header has to carry it onto. The ringing one is why the header
		// exists: an alarm sounding on a device that cannot hear "stop" used to look exactly like one
		// that could.
		"muted-clock":           {now: at, phase: "idle", weather: sky, muted: true},
		"lost-home-clock":       {now: at, phase: "idle", weather: sky, linkDown: linkNoHome},
		"lost-wifi-muted-clock": {now: at, phase: "idle", weather: sky, muted: true, linkDown: linkNoWifi},
		// A request that failed, in each kind of turn screen: one line where the answer would be.
		"turn-failed-classic":       {now: at, phase: "lingering", heard: "Turn off the porch light", failed: voice.FailedNoHome},
		"turn-failed-classic-alone": {now: at, phase: "lingering", failed: voice.FailedNoAssistant},
		"turn-failed-bars": {now: at, phase: "lingering", heard: "Turn off the porch light", failed: voice.FailedTimeout,
			eq: &eqView{level: make([]float64, eqBands), peak: make([]float64, eqBands), quiet: true}},
		"turn-failed-captions": {now: at, phase: "idle", weather: sky, cue: "lingering", failed: voice.FailedError},
		"muted-ringing-alarm": {now: at, phase: "idle", muted: true,
			ring: ringState{alarm: &alarm.Ring{Label: "Wake up"}, snoozable: true}, snooze: 9},
		"muted-call": {now: at, phase: "idle", muted: true,
			call: phone.State{Phase: phone.Talking, Peer: "104", Since: at.Add(-90 * time.Second)}},
		// Muted while a browser is asking to be let in. The footer used to show one of these instead
		// of the other; now they are on different edges and neither hides the other.
		"muted-setup-ask": {now: at, phase: "idle", weather: sky, muted: true, setupAsking: true},
		"call-ringing":    {now: at, phase: "idle", call: phone.State{Phase: phone.Ringing, Peer: "104"}},
		// A timer finishing during a call. This page is drawn over the ringing one, so without a
		// line here the noise has nothing on screen to explain it, and the buttons below belong to
		// the call.
		"call-with-timer-ringing": {now: at, phase: "idle", snooze: 9,
			call: phone.State{Phase: phone.Talking, Peer: "104", Since: at.Add(-90 * time.Second)},
			ring: ringState{timer: "Pasta"}},
		"call-talking": {now: at, phase: "idle", call: phone.State{Phase: phone.Talking, Peer: "104", Since: at.Add(-90 * time.Second)}},
		"settings-sound": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catSound, volume: 15, wakeWord: "Okay Nabu"}},
		"settings-sound-tone": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catSound, volume: 15, wakeWord: "Okay Nabu", cardScroll: 210}},
		"settings-sound-end": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catSound, volume: 15, wakeWord: "Okay Nabu", cardScroll: 1000}},
		"settings-display": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catDisplay, brightness: 70}},
		// Bluetooth's rows, Secure Connections among them (#183): on, as it comes, and turned off.
		"settings-connections": {now: at, phase: "idle", showSheet: true, bt: btaudio.State{Available: true, Remembered: "Speaker"},
			sheet: settings{cat: catConnections, wifiName: "Home", address: "192.168.1.50", wifiOK: true}},
		"settings-connections-sc-off": {now: at, phase: "idle", showSheet: true, bt: btaudio.State{Available: true, Remembered: "Speaker"},
			sheet: settings{cat: catConnections, wifiName: "Home", address: "192.168.1.50", wifiOK: true, btSCOff: true, cardScroll: 1000}},
		// The custom colors editor: a strip of swatches for each part of the theme, sized to the screen.
		"settings-colors": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catDisplay, colors: true}},
		"settings-display-mid": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catDisplay, brightness: 70, cardScroll: 420}},
		"settings-display-end": {now: at, phase: "idle", showSheet: true,
			sheet: settings{cat: catDisplay, brightness: 70, cardScroll: 2000}},
		// The volume slider over Now Playing (#825), from the speaker beside forward: here another room's
		// player followed, so the slider is its volume, named for it; on the strip and the modern page,
		// this device's own.
		"nowplaying-volume": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, libraryWord: "Library", queue: true,
			radio:     home.Radio{Followed: true, Playing: true, Now: "Kitchen", Title: "Some Jazz", Artist: "The Quartet", Music: true},
			volSlider: volumeSliderView{open: true, target: volumeTarget{followed: true, name: "Kitchen", level: 0.43}}},
		"nowplaying-modern-volume": {now: at, phase: "idle", nowPlaying: true, modernMusic: true, playing: true, weather: sky,
			radio:         home.Radio{Now: "Music Assistant", Title: "After the Rain", Artist: "The Glass Hours", Thumb: previewMusicCover()},
			musicPosition: media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1},
			volSlider:     volumeSliderView{open: true, target: volumeTarget{level: 0.6}}},
		"clock-music-strip-volume": {now: at, phase: "idle", weather: sky, strip: true, playing: true, libraryWord: "Library", queue: true,
			radio:     home.Radio{Now: "Music Assistant", Title: "Reason That I Sing", Artist: "Release", Music: true},
			volSlider: volumeSliderView{open: true, target: volumeTarget{level: 0.2, muted: true}}},
		"clock-music-strip": {now: at, phase: "idle", weather: sky, strip: true, playing: true,
			radio: home.Radio{Now: "Music Assistant", Title: "Reason That I Sing", Artist: "Release", Music: true}},
		// With Music Assistant set up: the Library button after forward, clear of the X.
		"clock-music-strip-library": {now: at, phase: "idle", weather: sky, strip: true, playing: true, libraryWord: "Library", queue: true,
			radio: home.Radio{Now: "Music Assistant", Title: "Reason That I Sing", Artist: "Release", Music: true}},
		// An episode in the strip: back and forward 30 seconds.
		"clock-music-strip-book": {now: at, phase: "idle", weather: sky, strip: true, playing: true, libraryWord: "Library", queue: true, spoken: true, speed: 1,
			radio: home.Radio{Now: "Music Assistant", Title: "Harbor Lights, Episode 12", Artist: "Harbor Radio"}},
		"clock-music-strip-paused": {now: at, phase: "idle", weather: sky, strip: true, paused: true,
			radio: home.Radio{Now: "Music Assistant", Title: "A Very Long Song Title That Has To Be Cut Short", Artist: "Somebody", Music: true}},
		// The words, in time: the line being sung large, the next dim; before the first line, three dots.
		"nowplaying-lyrics": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, hasLyric: true,
			lyric: home.Lyric{Line: "I've been walking down this winding road for longer than I can say", Next: "And every mile I think of you"},
			radio: home.Radio{Now: "Music Assistant", Title: "Winding Road", Artist: "The Made-Up Band", Music: true}},
		"nowplaying-lyrics-intro": {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, hasLyric: true,
			lyric: home.Lyric{Next: "First line of the song"},
			radio: home.Radio{Followed: true, Now: "Kitchen", Title: "Winding Road", Artist: "The Made-Up Band", Music: true}},
		// The settings lock's PIN pad, two digits in; and after a wrong one.
		"pin-pad":       {now: at, phase: "idle", weather: sky, pin: pinView{open: true, digits: 2, title: "Enter the PIN"}},
		"pin-pad-wrong": {now: at, phase: "idle", weather: sky, pin: pinView{open: true, title: "Enter the PIN", msg: "Wrong PIN"}},
		"nowplaying-faved": {now: at, phase: "idle", nowPlaying: true, playing: true, faved: true, weather: sky,
			radio: home.Radio{Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true}},
		"clock-missed": {now: at, phase: "idle", missed: "Missed: timer \"Pasta\" at 2:03 PM yesterday · and 1 more"},
		"settings-alarms": {now: at, phase: "idle", showSheet: true, snooze: 9,
			sheet: settings{cat: catAlarms}},
		"settings-alarms-end": {now: at, phase: "idle", showSheet: true, snooze: 9,
			sheet: settings{cat: catAlarms, cardScroll: 1000}},
		// The editor with the alarm's own wake light, scrolled to it.
		"settings-alarm-editor": {now: at, phase: "idle", showSheet: true, snooze: 9,
			sheet: settings{cat: catAlarms, cardScroll: 1000}, draft: &alarmDraft{
				alarm: config.Alarm{ID: "a", Hour: 6, Minute: 45, Days: config.DaysWeekdays, Label: "Wake up", Sunrise: 10, On: true}}},
	}

	// Weather alerts: the clock's badge, the page, a long one scrolled, and the pills over the rain map.
	wind := home.Alert{ID: "a", Event: "Wind Advisory", Severity: "Moderate", Sender: "NWS Omaha/Valley NE",
		Area: "Douglas; Sarpy; Cass", Ends: at.Add(20 * time.Hour), Color: home.AlertColor("Wind Advisory", ""), Here: true,
		Description: "What: North winds 15 to 25 mph with gusts up to 45 mph.\nWhere: Douglas, Sarpy and Cass counties.\nWhen: Until 6 AM Sunday.\nImpacts: Gusty winds will blow around unsecured objects.",
		Instruction: "Winds this strong can make driving difficult. Secure outdoor objects."}
	storm := home.Alert{ID: "b", Event: "Severe Thunderstorm Warning", Severity: "Severe", Sender: "NWS Omaha/Valley NE",
		Area: "Douglas", Ends: at.Add(40 * time.Minute), Color: home.AlertColor("Severe Thunderstorm Warning", ""), Here: true, Storm: true,
		Description: "At 2:05 PM, a severe thunderstorm was located near Elkhorn, moving east at 30 mph.", Instruction: "Move to an interior room."}
	alerts := home.AlertView{Here: []home.Alert{storm, wind}, Near: []home.Alert{storm, wind}}
	scenes["clock-alert"] = scene{now: at, phase: "idle", weather: sky, alerts: alerts}
	scenes["clock-alert-muted"] = scene{now: at, phase: "idle", weather: sky, alerts: alerts, muted: true}
	later := wind
	later.ID, later.Onset, later.Ends = "c", at.Add(26*time.Hour), at.Add(40*time.Hour)
	scenes["alert-page-later"] = scene{now: at, phase: "idle", showAlert: true, alerts: home.AlertView{Here: []home.Alert{later}}}
	many := home.AlertView{Here: []home.Alert{storm, wind,
		{ID: "d", Event: "Flood Watch", Color: home.AlertColor("Flood Watch", ""), Here: true},
		{ID: "e", Event: "Heat Advisory", Color: home.AlertColor("Heat Advisory", ""), Here: true},
		{ID: "f", Event: "Air Quality Alert", Color: home.AlertColor("Air Quality Alert", ""), Here: true}}}
	scenes["radar-alerts-many"] = scene{now: at, phase: "idle", showWeather: true, showRadar: true, alerts: many,
		radar: home.RadarView{Frames: []home.RadarFrame{{Image: image.NewRGBA(image.Rect(0, 0, showWide, showHigh)), At: at}},
			Home: image.Pt(showWide/2, showHigh/2)}}
	scenes["alert-page"] = scene{now: at, phase: "idle", showAlert: true, alerts: alerts}
	scenes["alert-page-2"] = scene{now: at, phase: "idle", showAlert: true, alertIdx: 1, alertScroll: 3, alerts: alerts}
	scenes["radar-alerts"] = scene{now: at, phase: "idle", showWeather: true, showRadar: true, alerts: alerts,
		radar: home.RadarView{Frames: []home.RadarFrame{{Image: image.NewRGBA(image.Rect(0, 0, showWide, showHigh)), At: at}},
			Home: image.Pt(showWide/2, showHigh/2), Places: []home.RadarPlace{{Name: "Omaha", At: image.Pt(470, 250), Pop: 480000}}}}

	// The light before an alarm, frame by frame: the same curve the panel follows, with the sun's
	// face on, for looking at away from a device at six in the morning.
	wake := at.Add(20 * time.Minute)
	for i := 0; i <= 20; i++ {
		p := float64(i) / 20
		scenes[fmt.Sprintf("sunrise-%02d", i)] = scene{
			now: wake.Add(-time.Duration((1-p)*20) * time.Minute), phase: "idle",
			sunrise: p, sunriseFace: true,
		}
	}

	// The calendar's views and the clock's next-up card, on a made-up week (calendar_look_test.go).
	for name, s := range calendarScenes() {
		scenes[name] = s
	}

	// Home faces (face1): an add-on's page as the home screen (plain and with small time overlay),
	// plus the Classic fallback when no scene is set.
	faceScene := hostScene{Root: addonapi.Column(
		addonapi.Title("KXYZ 101.1 FM"),
		addonapi.Text("Take It Easy · Eagles"),
		addonapi.Row(
			addonapi.Button("prev", "Prev", ""),
			addonapi.Button("play", "Play", ""),
			addonapi.Button("next", "Next", ""),
		),
	), Rev: 1, Set: 1}
	scenes["addon-face"] = scene{now: at, phase: "idle",
		addonFace: &addonFaceView{id: "radio", name: "Radio", sc: faceScene}}
	scenes["addon-face-time"] = scene{now: at, phase: "idle",
		addonFace: &addonFaceView{id: "radio", name: "Radio", sc: faceScene, showTime: true}}
	scenes["addon-face-fallback"] = scene{now: at, phase: "idle", weather: sky,
		style: styleFacts{kind: "addon:radio", chosen: true}}
	// Picture layout face (look1): a classic-radio-like canvas with a programmatically drawn
	// background (no binary assets).
	radioCanvas, _, radioImgs := previewRadioCanvas(false)
	scenes["addon-face-canvas"] = scene{now: at, phase: "idle",
		addonFace: &addonFaceView{id: "radio", name: "Radio",
			sc: hostScene{Root: radioCanvas, Rev: 1, Set: 1}, showTime: true,
			images: radioImgs, pics: picturesNow}}

	// Slideshow pass 2 previews: long-press hide sheet, memories collage title strip, and memory caption.
	photo := previewMusicCover()
	scenes["slideshow-hide-sheet"] = scene{now: at, phase: "idle",
		slideshowScreensaver: photo, slideshowOverlay: config.SlideshowOverlayOff,
		photoHide: &photoHideView{photoID: "media-source://media_source/local/trips/p1.jpg", folderID: "media-source://media_source/local/trips"}}
	scenes["slideshow-collage"] = scene{now: at, phase: "idle",
		slideshowScreensaver: photo, slideshowOverlay: config.SlideshowOverlaySmall,
		slideshowCollageTitle: home.CollageTitle("en", []int{2023, 2020, 2018})}
	scenes["slideshow-memory-caption"] = scene{now: at, phase: "idle",
		slideshowScreensaver: photo, slideshowOverlay: config.SlideshowOverlayOff,
		slideshowCaptions: []home.PhotoCaption{{Place: "Omaha", When: time.Date(2018, 9, 16, 12, 0, 0, 0, time.Local), YearsAgo: 8}}}

	dir := os.Getenv("SHOW_PREVIEW")
	// Every panel this build draws on. The Show 8 and the Skylight are not layouts of their own: they
	// are this one scaled, and the point of drawing them here is that the scaling can be looked at
	// without a device.
	for _, panel := range []struct {
		name       string
		wide, high int
	}{
		{"", showWide, showHigh},
		{"-show8", show8Wide, show8High},
		{"-skylight", skylightWide, skylightHigh},
	} {
		for name, s := range scenes {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			r := newRenderer(img)
			if s.modernMusic {
				cover, _ := r.modernMusicLayout()
				var sized screenSized
				s.radio.Thumb = sized.of(s.radio.Thumb, cover.Dx(), cover.Dy())
			}
			if s.slideshowScreensaver != nil {
				var sized screenSized
				s.slideshowScreensaver = sized.of(s.slideshowScreensaver, panel.wide, panel.high)
			}
			r.draw(s)
			if dir == "" {
				continue
			}
			f, err := os.Create(filepath.Join(dir, name+panel.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// previewMusicCover is made-up artwork for the renderer preview.
func previewMusicCover() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 240, 240))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{25, 41, 65, 255}), image.Point{}, draw.Src)
	r := newRenderer(img)
	r.disc(120, 108, 76, color.RGBA{59, 104, 125, 255})
	r.disc(120, 108, 53, color.RGBA{117, 169, 165, 255})
	r.disc(120, 108, 29, color.RGBA{242, 191, 141, 255})
	return img
}

// A size written as a literal in this package is in the Show 5's pixels, and the Show 8 scales them.
// These are the two ends of that: 4:3 across, so 40 becomes 53 and the clock's 230 becomes 307.
func TestFixedSizesScaleToTheShow8(t *testing.T) {
	show5 := &paint{w: showWide, h: showHigh, sNum: showWide, sDen: drawnFor}
	show8 := &paint{w: show8Wide, h: show8High, sNum: show8Wide, sDen: drawnFor}

	if show5.scaled() {
		t.Error("the panel the layout was drawn for reports itself as scaled")
	}
	if !show8.scaled() {
		t.Error("the Show 8 reports itself as unscaled")
	}
	for _, c := range []struct{ in, want int }{
		{0, 0}, {1, 1}, {3, 4}, {40, 53}, {230, 307}, {-40, -53},
	} {
		if got := show5.s(c.in); got != c.in {
			t.Errorf("a Show 5 scaled %d to %d; it must not scale at all", c.in, got)
		}
		if got := show8.s(c.in); got != c.want {
			t.Errorf("a Show 8 scaled %d to %d, want %d", c.in, got, c.want)
		}
	}
}

// The sound control is drawn and found in the same frame: what is drawn is what is tappable, and a
// frame that does not draw it leaves nothing tappable behind. A control that moved while its tap
// stayed where it was would silence nothing, or take the view down when somebody reached for the
// sound.
func TestTheCameraSoundControlIsWhereItIsDrawn(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	r := newRenderer(img)
	cam := scene{now: at, phase: "idle", showCamera: true,
		camera: home.CameraView{Entity: "camera.deck", Name: "Deck"}}

	r.draw(cam)
	if r.cameraSoundTapped(image.Pt(r.w/2, r.h/2)) {
		t.Fatal("a tap found a sound control where the page draws none")
	}

	// The widest the control ever says, so this is inside the box whatever it is carrying.
	box := r.cameraSoundBox("Unmute")
	centre := box.Min.Add(image.Pt(box.Dx()/2, box.Dy()/2))

	cam.cameraSound, cam.cameraSoundLive = true, true
	r.draw(cam)
	if !r.cameraSoundTapped(centre) {
		t.Fatalf("a tap on the sound control, at %v, was missed", centre)
	}
	if r.cameraSoundTapped(image.Pt(r.margin, r.h-11)) {
		t.Fatal("a tap on the hint was taken for the sound control")
	}

	// Silenced, taken by an announcement, or never arrived: the control is still there, offering to ask
	// for the sound again. Drawn only while it is playing, muting would be a door that only closes.
	cam.cameraSoundLive = false
	r.draw(cam)
	if !r.cameraSoundTapped(centre) {
		t.Fatal("a sound that is not playing lost its control, so it could not be asked for again")
	}

	cam.cameraSound = false
	r.draw(cam)
	if r.cameraSoundTapped(centre) {
		t.Fatal("the control was left tappable for a view with no sound")
	}
}

// The control is measured from the words it carries and the face they are drawn in rather than being a
// fixed size: it has to hold "Unmute" on the panel the page is drawn for and on a wider one, and both to
// be on the page at all.
func TestTheCameraSoundControlFitsWhatItSays(t *testing.T) {
	for _, size := range []image.Rectangle{image.Rect(0, 0, drawnFor, 600), image.Rect(0, 0, 1280, 800)} {
		r := newRenderer(image.NewRGBA(size))
		for _, label := range []string{"Mute", "Unmute"} {
			b := r.cameraSoundBox(label)
			if b.Dx() < r.width(r.tiny, label) {
				t.Errorf("%dx%d: %q is %d wide in a box of %d", size.Dx(), size.Dy(), label, r.width(r.tiny, label), b.Dx())
			}
			if b.Max.X > r.w-r.margin || b.Min.Y < 0 || b.Max.Y > r.h {
				t.Errorf("%dx%d: %q is drawn off the page at %v", size.Dx(), size.Dy(), label, b)
			}
		}
	}
}
