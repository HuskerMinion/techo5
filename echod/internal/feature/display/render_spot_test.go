//go:build spot

package display

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/notify"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/remind"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The dials: each item's rest puts it at the top, a tap lands on the item under it or the middle, and
// snapping always takes the short way round.
func TestDialGeometry(t *testing.T) {
	for _, items := range [][]menuItem{mainItems, cameraItems(make([]config.Camera, 5))} {
		n := len(items)
		for i := range items {
			rot := restFor(i, n)
			if got := topItem(rot, n); got != i {
				t.Errorf("n=%d rest for %d: top is %d", n, i, got)
			}
			x, y := itemPos(i, n, rot)
			if math.Abs(x-center) > 0.5 || math.Abs(y-(center-dialR)) > 0.5 {
				t.Errorf("n=%d item %d at rest is at %.1f,%.1f, not the top", n, i, x, y)
			}
			for j := range items {
				jx, jy := itemPos(j, n, rot)
				if got, middle := dialHitAt(int(math.Round(jx)), int(math.Round(jy)), rot, n); middle || got != j {
					t.Errorf("n=%d rot for %d: tap on item %d hit %d (middle %v)", n, i, j, got, middle)
				}
			}
		}
		if d := nearestRest(restFor(0, n), n-1, n) - restFor(0, n); math.Abs(d) > math.Pi {
			t.Errorf("n=%d snapping from 0 to %d turns %.2f rad, the long way", n, n-1, d)
		}
	}
	if _, middle := dialHitAt(center, center, 0, len(mainItems)); !middle {
		t.Error("the center is not the middle")
	}
}

// testPicture is a 640x480 gradient with a bright square, to see the crop and the mirror.
func testPicture() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 640; x++ {
			j := (y*640 + x) * 4
			img.Pix[j], img.Pix[j+1], img.Pix[j+2], img.Pix[j+3] = uint8(x*255/639), uint8(y*255/479), 120, 255
			if x > 380 && x < 460 && y > 200 && y < 280 {
				img.Pix[j], img.Pix[j+1], img.Pix[j+2] = 255, 255, 255
			}
		}
	}
	return img
}

// Every scene draws without panicking; with SPOT_PREVIEW set to a directory, each is written there as
// a PNG to look at.
func TestRoundScenesDraw(t *testing.T) {
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°"}
	var week []hass.Day
	for i, c := range []string{"partlycloudy", "rainy", "lightning-rainy", "sunny", "snowy", "cloudy"} {
		week = append(week, hass.Day{When: at.AddDate(0, 0, i), Condition: c, High: float64(78 - 3*i), Low: float64(55 - 2*i), Rain: 10 * i})
	}
	scenes := map[string]roundScene{
		"lost-home-spot":                {now: at, phase: "idle", weather: sky, linkDown: linkNoHome},
		"portal-sign-in-spot":           {now: at, phase: "idle", weather: sky, linkDown: linkPortal},
		"portal-notice-spot":            {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalNotice, episode: 1, capable: true, mac: "02:00:00:00:ab:12"}},
		"portal-notice-no-hotspot-spot": {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalNotice, episode: 1, mac: "02:00:00:00:ab:12"}},
		"portal-starting-spot":          {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalStarting, episode: 1, capable: true}},
		"portal-hotspot-spot": {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalRunning, episode: 1, capable: true, name: "TECHO5-AB12",
			password: "k7mq3vtx9cwe", code: "WIFI:T:WPA;S:TECHO5-AB12;P:k7mq3vtx9cwe;;", left: 9*time.Minute + 41*time.Second, phones: 1}},
		"portal-online-spot":   {now: at, phase: "idle", portal: &portalView{page: portalOnline, episode: 1, capable: true}},
		"portal-failed-spot":   {now: at, phase: "idle", linkDown: linkPortal, portal: &portalView{page: portalFailed, episode: 1, mac: "02:00:00:00:ab:12"}},
		"lost-wifi-muted-spot": {now: at, phase: "idle", weather: sky, muted: true, linkDown: linkNoWifi},
		"lost-home-night-spot": {now: at, phase: "idle", redClock: true, linkDown: linkNoHome},
		"failed-spot":          {now: at, phase: "lingering", heard: "Turn off the porch light", failed: voice.FailedNoHome},
		"failed-spot-alone":    {now: at, phase: "lingering", failed: voice.FailedNoAssistant},
		"failed-spot-bars":     {now: at, phase: "lingering", heard: "Turn off the porch light", failed: voice.FailedTimeout, eq: &eqView{level: make([]float64, eqBands), peak: make([]float64, eqBands), quiet: true}},
		"failed-spot-captions": {now: at, phase: "idle", weather: sky, cue: "lingering", failed: voice.FailedError},
		"clock-weather":        {now: at, phase: "idle", weather: sky, timers: []timer.Countdown{{Left: 272 * time.Second, Total: 600 * time.Second, Active: true}}},
		"menu-weather":         {now: at, phase: "idle", weather: sky, menuOpen: true, menuMode: modeMain, menuSel: 4, menuRot: restFor(4, len(mainItems))},
		"weather":              {now: at, phase: "idle", weather: sky, forecast: week, menuOpen: true, menuMode: modeWeather},
		"weather-now":          {now: at, phase: "idle", weather: home.Weather{Condition: "clear-night", Temp: "58°"}, menuOpen: true, menuMode: modeWeather},
		"weather-partly-night": {now: at, phase: "idle", weather: home.Weather{Condition: home.PartlyCloudyNight, Temp: "58°"}, forecast: week, menuOpen: true, menuMode: modeWeather},
		"clock-weather-night":  {now: at, phase: "idle", weather: home.Weather{Condition: home.PartlyCloudyNight, Temp: "58°"}},
		"weather-none":         {now: at, phase: "idle", menuOpen: true, menuMode: modeWeather},
		"nowplaying":           {now: at, phase: "idle", nowPlaying: true, playing: true, weather: sky, radio: home.Radio{Now: "KXYZ 101.1", Title: "Take It Easy", Artist: "Eagles", Art: testPicture(), Thumb: testPicture()}},
		"nowplaying-logo":      {now: at, phase: "idle", nowPlaying: true, playing: true, radio: home.Radio{Now: "Morning News 850", Logo: true, Thumb: testPicture()}},
		"cameras":              {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.deck", Name: "Deck", Frame: testPicture()}, menuOpen: true, menuMode: modeCameras, menuSel: 1, menuRot: restFor(1, 3), cameras: []config.Camera{{Entity: home.LocalCamera, Name: "This Spot"}, {Entity: "camera.deck", Name: "Deck"}, {Entity: "camera.front_door", Name: "Front door"}}},
		"contacts":             {now: at, phase: "idle", menuOpen: true, menuMode: modeContacts, phoneReady: true, houseReady: true, contacts: []phone.Callee{{Name: "Kitchen", Device: true}, {Name: "Garage", Device: true}, {Name: "Alex", Number: "15551234567"}, {Name: "Sam", Number: "15557654321"}, {Name: "Laundry Room", Number: "101"}, {Name: "Bathroom", Number: "102"}, {Name: "Office", Number: "104"}}, contactTop: 1},
		"clock-call-button":    {now: at, phase: "idle", weather: home.Weather{Condition: "partlycloudy", Temp: "72°"}, callButton: true},
		"pin-pad":              {now: at, phase: "idle", pin: pinView{open: true, digits: 3, title: "Enter the PIN", msg: "Wrong PIN"}},
		"cameras-many":         {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.c3", Name: "Deck"}, menuOpen: true, menuMode: modeCameras, menuSel: 3, menuRot: restFor(3, 9), cameras: []config.Camera{{Entity: "local", Name: "This Spot"}, {Entity: "camera.c1", Name: "Front door"}, {Entity: "camera.c2", Name: "Garage side"}, {Entity: "camera.c3", Name: "Deck"}, {Entity: "camera.c4", Name: "Dining room"}, {Entity: "camera.c5", Name: "Garage inside"}, {Entity: "camera.c6", Name: "Shed front"}, {Entity: "camera.c7", Name: "Shed back"}, {Entity: "camera.c8", Name: "Garage front"}}},
		"menu-call":            {now: at, phase: "idle", menuOpen: true, menuMode: modeMain, menuSel: 1, menuRot: restFor(1, len(mainItems)), phoneReady: true, contactCount: 4},
		"ringing-alarm":        {now: at, phase: "idle", ringing: ringing{alarm: &alarm.Ring{Label: "Wake up", At: at}, snoozeIn: 9}},
		"ringing-timer":        {now: at, phase: "idle", ringing: ringing{timer: "pasta", timerOn: true}},
		// Quieted by a button press and waiting to be told what that meant. It wears the ringing
		// face while making no sound, so the face has to say which of the two it is.
		"ringing-silenced": {now: at, phase: "idle",
			ringing: ringing{alarm: &alarm.Ring{Label: "Wake up", At: at}, snoozeIn: 9, silenced: true}},
		"ringing-silenced-timer": {now: at, phase: "idle",
			ringing: ringing{timer: "pasta", timerOn: true, silenced: true}},
		"nowplaying-paused": {now: at, phase: "idle", nowPlaying: true, paused: true, radio: home.Radio{Chosen: "Morning News"}},
		"nowplaying-music-assistant": {now: at, phase: "idle", nowPlaying: true, playing: true,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true}},
		"nowplaying-modes-off": {now: at, phase: "idle", nowPlaying: true, playing: true,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true,
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Repeat: "off"}}},
		"nowplaying-modes-on": {now: at, phase: "idle", nowPlaying: true, playing: true,
			radio: home.Radio{Playing: true, Now: "Music Assistant", Title: "Some Jazz", Artist: "The Quartet", Music: true,
				Modes: home.PlayModes{Entity: "media_player.kitchen", CanShuffle: true, CanRepeat: true, Shuffle: true, Repeat: "one"}}},
		"nowplaying-music-assistant-radio": {now: at, phase: "idle", nowPlaying: true, playing: true,
			radio: home.Radio{Playing: true, Now: "Music Assistant  ·  YES 933", Title: "Take It Easy", Artist: "Eagles", Music: true}},
		"radio-list":    {now: at, phase: "idle", playing: true, menuOpen: true, menuMode: modeRadio, radioSel: 2, radio: home.Radio{Configured: true, Source: "local", Sources: 2, Now: "KXYZ 101.1", Stations: []string{"KAAA 90.1", "KXYZ 101.1", "The Mountain 99.5 Classic Rock and More", "KBBB 104.3"}}},
		"radar-loading": {now: at, phase: "idle", menuOpen: true, menuMode: modeWeather, radarOn: true, radar: home.RadarView{Loading: true}},
		"radar":         {now: at, phase: "idle", menuOpen: true, menuMode: modeWeather, radarOn: true, radar: home.RadarView{Frames: []home.RadarFrame{{Image: testPicture(), At: at}}}},
		"camera-none":   {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door", Name: "Front door"}},
		"camera":        {now: at, phase: "idle", showCamera: true, cameraLive: true, camera: home.CameraView{Entity: home.LocalCamera, Name: "This Spot", Frame: testPicture()}},
		"menu-camera":   {now: at, phase: "idle", cameraLive: true, menuOpen: true, menuMode: modeMain, menuSel: 5, menuRot: restFor(5, len(mainItems))},
		"bt-pairing":    {now: at, phase: "idle", btPairing: true, weather: sky},
		"clock":         {now: at, phase: "idle", volume: 12, maxVolume: 30},
		"clock-timer":   {now: at, phase: "idle", timers: []timer.Countdown{{Name: "pasta", Left: 4*time.Minute + 32*time.Second, Total: 10 * time.Minute, Active: true}}},
		"muted":         {now: at, phase: "idle", muted: true},
		"muted-subtle":  {now: at, phase: "idle", muted: true, mutedSubtle: true},
		"listening":     {now: at, phase: "listening"},
		"thinking":      {now: at, phase: "thinking", heard: "what's the weather going to be like this afternoon"},
		"replying":      {now: at, phase: "replying", heard: "what time is it", reply: "It's 2:07 PM. Have a great afternoon, and don't forget the pasta timer is still running in the kitchen."},
		"volume":        {now: at, phase: "idle", volume: 18, maxVolume: 30, showVolume: true},
		"menu":          {now: at, phase: "idle", volume: 12, menuOpen: true, menuMode: modeMain, menuSel: 0, menuRot: restFor(0, len(mainItems))},
		"menu-timers":   {now: at, phase: "idle", menuOpen: true, menuMode: modeMain, menuSel: 6, menuRot: restFor(6, len(mainItems)) + 0.3, timers: []timer.Countdown{{Left: 272 * time.Second, Total: 600 * time.Second, Active: true}}},
		"jog-volume":    {now: at, phase: "idle", menuOpen: true, menuMode: modeVolume, volume: 14, maxVolume: 30},
		// Now Playing's volume ring, from the speaker beside the picture (#825): another room's player
		// followed, named, its level a percentage; and this device's own, in its steps.
		"nowplaying-volume": {now: at, phase: "idle", menuOpen: true, menuMode: modeMusicVolume, volume: 43, maxVolume: 100,
			volTarget: volumeTarget{followed: true, name: "Kitchen", level: 0.43}},
		"nowplaying-volume-device": {now: at, phase: "idle", menuOpen: true, menuMode: modeMusicVolume, volume: 14, maxVolume: 30,
			volTarget: volumeTarget{level: 14.0 / 30}},
		"setup-ask": {now: at, phase: "idle", setupAsking: true},
		"house-word-ask": {now: at, phase: "idle", setupAsking: true,
			join: houseword.Ask{ID: "1", From: "Kitchen", Address: "192.0.2.7", Code: "042 917"}},
		// An offer whose sender is not where the device of that name is on the network.
		"house-word-elsewhere": {now: at, phase: "idle", setupAsking: true,
			join: houseword.Ask{ID: "1", From: "Kitchen", Address: "192.0.2.99", Code: "042 917", Elsewhere: true}},
		// An offer whose name two devices on the network answer to.
		"house-word-doubled": {now: at, phase: "idle", setupAsking: true,
			join: houseword.Ask{ID: "1", From: "Kitchen", Address: "192.0.2.7", Code: "042 917", Elsewhere: true, Doubled: true}},
		"record-word-take": {now: at, phase: "idle", setupAsking: true,
			takes: takes.Card{ID: 2, Phase: takes.Recording, Run: true, Take: 7, Of: 20, Gap: 3 * time.Second, Listening: true}},
		"record-word-again": {now: at, phase: "idle", setupAsking: true,
			takes: takes.Card{ID: 2, Phase: takes.Recording, Run: true, Take: 7, Of: 20, Gap: 3 * time.Second, Missed: true}},
		"announcement": {now: at, phase: "idle", showAnnouncement: true, announcement: announce.Message{From: "Guest's Desk", Text: "dinner is ready, come down"}},
		"announcement-voice": {now: at, phase: "idle", showAnnouncement: true,
			announcement: announce.Message{From: "Laundry Room"}},
		"notification": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Washer", Icon: "mdi:washing-machine", Message: "The washing machine is done"}},
		"notification-under-camera": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door", Name: "Front door", Frame: testPicture()},
			showNotification: true, notification: notify.Notification{Kind: notify.Text, Title: "Washer", Message: "The washing machine is done"}},
		// The device's own notes (home/hint.go): a station Home Assistant never started, the star refused.
		"notification-radio-hint": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Radio", Message: home.HintText(home.NoStartHint), Own: true}},
		"notification-favorite-hint": {now: at, phase: "idle", weather: sky, showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "Favorites", Message: home.HintText(home.FavoriteHint), Own: true}},
		"notification-bare": {now: at, phase: "idle", showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Message: "Done"}},
		"notification-longest": {now: at, phase: "idle", showNotification: true,
			notification: notify.Notification{Kind: notify.Text, Title: "A title that runs on and on past the face",
				Message: "Move the washing to the dryer, then put the towels on the rack by the back door and the sheets on the line"}},
		"camera-captioned": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door",
			Name: "Front door", Frame: testPicture(), Caption: &home.Caption{ID: "1", Title: "Doorbell", Message: "Someone is at the front door, and has been for a while"}}},
		"camera-captioned-long-title": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door",
			Name: "Front door", Frame: testPicture(), Caption: &home.Caption{ID: "1", Title: "Somebody has been standing at the front door for a very long time", Message: "Come and see"}}},
		"camera-wordless": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "camera.front_door",
			Name: "Front door", Frame: testPicture(), Caption: &home.Caption{ID: "1"}}},
		"camera-captioned-error": {now: at, phase: "idle", showCamera: true, camera: home.CameraView{Entity: "/local/a.png",
			Name: "Notification", Error: "404 Not Found", Caption: &home.Caption{ID: "1", Message: "The picture could not be fetched"}}},
		"reminder": {now: at, phase: "idle", showReminder: true,
			reminder: remind.Reminder{Label: "Take the trash out"}},
		// Longer than the box: the words scroll rather than stopping after two lines, at rest and
		// dragged to the end.
		"reminder-long": {now: at, phase: "idle", showReminder: true, reminderFrom: "Kitchen",
			reminder: remind.Reminder{Label: "Check the boiling eggs — they've been on for 10 minutes now, take them off before they crack"}},
		"reminder-long-end": {now: at, phase: "idle", showReminder: true, reminderFrom: "Kitchen", reminderScroll: 1 << 20,
			reminder: remind.Reminder{Label: "Check the boiling eggs — they've been on for 10 minutes now, take them off before they crack"}},
		"announce-recording": {now: at, phase: "idle", announceRecording: true, announcePeers: 3},
		// Muted while an announcement has the face: the one place the state was invisible, and the
		// one time somebody is reaching for the button.
		"announcement-muted": {now: at, phase: "idle", muted: true, showAnnouncement: true,
			announcement: announce.Message{From: "Laundry Room"}},
		"menu-announce": {now: at, phase: "idle", menuOpen: true, menuMode: modeMain,
			menuSel: 8, menuRot: restFor(8, len(mainItems)), announceReady: true, announcePeers: 3},
		"settings-general":  spotScene(catGeneral),
		"settings-display":  spotScene(catDisplay),
		"settings-tzpick":   spotPicker(catGeneral, "timezone"),
		"settings-tzcommon": spotPicker(catGeneral, "timezone:Common"),
		"settings-sound":    spotScene(catSound),
		"settings-privacy":  spotScene(catSecurity),
		"clock-missed":      {now: at, phase: "idle", missed: "Missed: timer \"Pasta\" at 2:03 PM"},
		"settings-alarms":   spotScene(catAlarms),
		"settings-alarms-end": func() roundScene {
			s := spotScene(catAlarms)
			s.sheet.st.cardScroll = 1000
			return s
		}(),
		// Home faces (face1): an add-on's page on the round screen (plain and with top time), plus
		// the Classic fallback when no scene is set.
		"addon-face": {now: at, phase: "idle", addonFace: &addonFaceView{
			id: "radio", name: "Radio",
			sc: hostScene{Root: addonapi.Column(
				addonapi.Title("KXYZ 101.1"),
				addonapi.Text("Take It Easy"),
				addonapi.Row(addonapi.Button("prev", "Prev", ""), addonapi.Button("play", "Play", ""), addonapi.Button("next", "Next", "")),
			), Rev: 1, Set: 1},
		}},
		"addon-face-time": {now: at, phase: "idle", addonFace: &addonFaceView{
			id: "radio", name: "Radio", showTime: true,
			sc: hostScene{Root: addonapi.Column(
				addonapi.Title("KXYZ 101.1"),
				addonapi.Text("Take It Easy"),
				addonapi.Row(addonapi.Button("prev", "Prev", ""), addonapi.Button("play", "Play", ""), addonapi.Button("next", "Next", "")),
			), Rev: 1, Set: 1},
		}},
		"addon-face-fallback": {now: at, phase: "idle", weather: sky,
			style: styleFacts{kind: "addon:radio", chosen: true}},
		// Picture layout face (look1): a classic-radio-like canvas on the round screen with a
		// programmatically drawn background (no binary assets).
		"addon-face-canvas": func() roundScene {
			radioCanvas, _, radioImgs := previewRadioCanvas(true)
			return roundScene{now: at, phase: "idle", addonFace: &addonFaceView{
				id: "radio", name: "Radio", showTime: true,
				sc:     hostScene{Root: radioCanvas, Rev: 1, Set: 1},
				images: radioImgs, pics: picturesNow,
			}}
		}(),
	}
	// Bluetooth's rows, Secure Connections among them (#183): on, as it comes, and turned off.
	scenes["settings-connections"] = spotScene(catConnections)
	scOff := spotScene(catConnections)
	scOff.sheet.st.btSCOff, scOff.sheet.st.cardScroll = true, 1000
	scenes["settings-connections-sc-off"] = scOff
	// Weather alerts: the clock's pill, the alert face (a second one, scrolled), the rain map's pill.
	wind := home.Alert{ID: "a", Event: "Wind Advisory", Severity: "Moderate", Sender: "NWS Omaha/Valley NE",
		Ends: at.Add(20 * time.Hour), Color: home.AlertColor("Wind Advisory", ""), Here: true,
		Description: "What: North winds 15 to 25 mph with gusts up to 45 mph.\nWhere: Douglas, Sarpy and Cass counties.",
		Instruction: "Secure outdoor objects."}
	storm := home.Alert{ID: "b", Event: "Severe Thunderstorm Warning", Severity: "Severe", Ends: at.Add(40 * time.Minute),
		Color: home.AlertColor("Severe Thunderstorm Warning", ""), Here: true, Storm: true,
		Description: "At 2:05 PM, a severe thunderstorm was located near Elkhorn, moving east at 30 mph.", Instruction: "Move to an interior room."}
	alerts := home.AlertView{Here: []home.Alert{storm, wind}, Near: []home.Alert{storm, wind}}
	scenes["clock-alert"] = roundScene{now: at, phase: "idle", weather: sky, alerts: alerts}
	scenes["alert-face"] = roundScene{now: at, phase: "idle", showAlert: true, alerts: alerts}
	scenes["alert-face-2"] = roundScene{now: at, phase: "idle", showAlert: true, alertIdx: 1, alertScroll: 2, alerts: alerts}
	scenes["radar-alert"] = roundScene{now: at, phase: "idle", menuOpen: true, menuMode: modeWeather, radarOn: true, alerts: alerts,
		radar: home.RadarView{Frames: []home.RadarFrame{{Image: testPicture(), At: at}}}}

	// The red night clock in its three looks, at 3:47 in the morning, muted, and with four figures.
	late := time.Date(2026, 9, 17, 3, 47, 0, 0, time.Local)
	for name, style := range map[string]string{"red": nightStylePlain, "led": nightStyleLED, "flip": nightStyleFlip} {
		scenes["night-"+name] = roundScene{now: late, phase: "idle", redClock: true, redStyle: style}
	}
	scenes["night-red-muted"] = roundScene{now: late, phase: "idle", redClock: true, muted: true}
	scenes["night-flip-four"] = roundScene{now: late.Add(19 * time.Hour), phase: "idle", redClock: true, redStyle: nightStyleFlip}
	scenes["night-led-four"] = roundScene{now: late.Add(19 * time.Hour), phase: "idle", redClock: true, redStyle: nightStyleLED}

	// The light before an alarm on the round face, frame by frame.
	wake := at.Add(20 * time.Minute)
	for i := 0; i <= 20; i++ {
		p := float64(i) / 20
		scenes[fmt.Sprintf("sunrise-%02d", i)] = roundScene{
			now: wake.Add(-time.Duration((1-p)*20) * time.Minute), phase: "idle",
			sunrise: p, sunriseFace: true,
		}
	}

	// A turn in the Wave and Bars styles: listening, thinking, a reply, a long one, and at night.
	listen, listenPk := eqVoice(0.62, 1)
	reply, replyPk := eqVoice(0.95, 7)
	night, nightPk := eqVoice(0.8, 11)
	for _, wave := range []bool{false, true} {
		style := "bars"
		if wave {
			style = "wave"
		}
		think := eqFor("thinking", false, at)
		think.wave = wave
		scenes["turn-"+style+"-listening"] = roundScene{now: at, phase: "listening", eq: &eqView{level: listen, peak: listenPk, wave: wave}}
		scenes["turn-"+style+"-thinking"] = roundScene{now: at, phase: "thinking", heard: "What's the weather tomorrow?", eq: think}
		scenes["turn-"+style+"-replying"] = roundScene{now: at, phase: "replying", heard: "What's the weather tomorrow?",
			reply: "Tomorrow will be sunny, with a high of 74 and a low of 51.", eq: &eqView{level: reply, peak: replyPk, wave: wave}}
		scenes["turn-"+style+"-long"] = roundScene{now: at, phase: "replying", heard: "Tell me about the Apollo program",
			reply: "The Apollo program was the United States human spaceflight program that landed the first humans on the Moon, from 1969 to 1972.",
			eq:    &eqView{level: reply, peak: replyPk, wave: wave}}
		scenes["turn-"+style+"-night"] = roundScene{now: at, phase: "replying", heard: "Turn off the bedroom light", reply: "Bedroom light is off.",
			eq: &eqView{level: night, peak: nightPk, night: true, wave: wave}}
	}
	// The pictures of turn_visual.go, which take the turn's phase.
	for _, style := range []string{"vu", "orb", "hal", "face"} {
		think := eqFor("thinking", false, at)
		think.style, think.phase = style, "thinking"
		scenes["turn-"+style+"-listening"] = roundScene{now: at, phase: "listening", eq: &eqView{level: listen, peak: listenPk, style: style, phase: "listening"}}
		scenes["turn-"+style+"-thinking"] = roundScene{now: at, phase: "thinking", heard: "What's the weather tomorrow?", eq: think}
		scenes["turn-"+style+"-replying"] = roundScene{now: at, phase: "replying", heard: "What's the weather tomorrow?",
			reply: "Tomorrow will be sunny, with a high of 74 and a low of 51.", eq: &eqView{level: reply, peak: replyPk, style: style, phase: "replying"}}
		scenes["turn-"+style+"-night"] = roundScene{now: at, phase: "replying", heard: "Turn off the bedroom light", reply: "Bedroom light is off.",
			eq: &eqView{level: night, peak: nightPk, night: true, style: style, phase: "replying"}}
	}

	// Slideshow pass 2 previews: long-press hide sheet (screensaver and background), memories collage,
	// and memory single photo caption.
	spotPhoto := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			spotPhoto.SetRGBA(x, y, color.RGBA{uint8(x * 200 / side), uint8(y * 160 / side), 110, 255})
		}
	}
	scenes["slideshow-hide-sheet"] = roundScene{now: at, phase: "idle",
		slideshowScreensaver: spotPhoto, slideshowOverlay: config.SlideshowOverlayOff,
		photoHide: &photoHideView{photoID: "media-source://media_source/local/trips/p1.jpg", folderID: "media-source://media_source/local/trips"}}
	scenes["slideshow-hide-sheet-bg"] = roundScene{now: at, phase: "idle", weather: sky,
		slideshow: spotPhoto,
		photoHide: &photoHideView{photoID: "media-source://media_source/local/trips/p1.jpg", folderID: "media-source://media_source/local/trips", fromBg: true}}
	scenes["slideshow-collage"] = roundScene{now: at, phase: "idle",
		slideshowScreensaver: spotPhoto, slideshowOverlay: config.SlideshowOverlayOff,
		slideshowCollageTitle: home.CollageTitle("en", []int{2023, 2020, 2018})}
	scenes["slideshow-memory-caption"] = roundScene{now: at, phase: "idle",
		slideshowScreensaver: spotPhoto, slideshowOverlay: config.SlideshowOverlayOff,
		slideshowCaptions: []home.PhotoCaption{{Place: "Omaha", When: time.Date(2018, 9, 16, 12, 0, 0, 0, time.Local), YearsAgo: 8}}}

	dir := os.Getenv("SPOT_PREVIEW")
	for name, s := range scenes {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		faceState.set = false // each a face of its own, not the last one's easing toward it
		newRoundRenderer(img).draw(s)
		if dir == "" {
			continue
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

// One replying frame of a turn in each style, the page it spends longest on; for timing on a Spot.
func BenchmarkSpotTurnFrame(b *testing.B) {
	for _, wave := range []bool{false, true} {
		name := "bars"
		if wave {
			name = "wave"
		}
		b.Run(name, func(b *testing.B) {
			level, peak := eqVoice(0.95, 7)
			s := roundScene{now: time.Now(), phase: "replying", heard: "What's the weather tomorrow?",
				reply: "Tomorrow will be sunny, with a high of 74 and a low of 51.", eq: &eqView{level: level, peak: peak, wave: wave}}
			r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
			for i := range b.N {
				s.now = s.now.Add(100 * time.Millisecond * time.Duration(i%2))
				r.draw(s)
			}
		})
	}
}

// spotPicker is a settings card with one row's list of choices open.
func spotPicker(cat category, row string) roundScene {
	sc := spotScene(cat)
	sc.sheet.st.picker = row
	return sc
}

// The same on the round face: the control is where the face says it is, and a frame without the sound
// leaves nothing tappable. A circle has no corner, so this is the bottom bar, and the tap has to
// follow it there.
func TestTheCameraSoundControlIsWhereItIsDrawnOnTheSpot(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	r := newRoundRenderer(img)
	cam := roundScene{now: at, phase: "idle", showCamera: true,
		camera: home.CameraView{Entity: "camera.deck", Name: "Deck"}}
	// The widest the control ever says, so this is inside the bar whatever it is carrying.
	box := cameraSoundBox(r.width(r.label, "Unmute") + 24)
	centre := box.Min.Add(image.Pt(box.Dx()/2, box.Dy()/2))

	r.draw(cam)
	if r.cameraSoundTapped(centre.X, centre.Y) {
		t.Fatal("a tap found a sound control where the face draws none")
	}

	cam.cameraSound, cam.cameraSoundLive = true, true
	r.draw(cam)
	if !r.cameraSoundTapped(centre.X, centre.Y) {
		t.Fatalf("a tap on the sound control, at %v, was missed", centre)
	}

	// Silenced, taken, or never arrived: the control stays, offering to ask for it again.
	cam.cameraSoundLive = false
	r.draw(cam)
	if !r.cameraSoundTapped(centre.X, centre.Y) {
		t.Fatal("a sound that is not playing lost its control, so it could not be asked for again")
	}

	cam.cameraSound = false
	r.draw(cam)
	if r.cameraSoundTapped(centre.X, centre.Y) {
		t.Fatal("the control was left tappable for a view with no sound")
	}

	// It has to hold the words it is given, on the face it is drawn with.
	for _, label := range []string{"Mute", "Unmute"} {
		if b := cameraSoundBox(r.width(r.label, label) + 24); b.Dx() < r.width(r.label, label) {
			t.Errorf("%q does not fit the bar it is drawn in", label)
		}
	}
}

// The idle ring's gray track goes with the setting, and a timer still draws its rim (#431).
func TestIdleRingHidden(t *testing.T) {
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	foot := image.Pt(center, center+(rimIn+rimOut)/2)
	rimAt := func(s roundScene) color.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		faceState.set = false
		newRoundRenderer(img).draw(s)
		return img.RGBAAt(foot.X, foot.Y)
	}
	if got := rimAt(roundScene{now: at, phase: "idle"}); got != colTrack {
		t.Errorf("idle rim = %v, want the track %v", got, colTrack)
	}
	if got := rimAt(roundScene{now: at, phase: "idle", noIdleRing: true}); got == colTrack {
		t.Errorf("idle rim with the ring hidden is still the track")
	}
	countdown := []timer.Countdown{{Left: 30 * time.Second, Total: time.Minute}}
	if got := rimAt(roundScene{now: at, phase: "idle", noIdleRing: true, timers: countdown}); got == colBackground {
		t.Errorf("a timer's rim was hidden with the idle ring")
	}
}

// On the Spot's 330 px label row, a compound source like "Music Assistant  ·  YES 933" would clip
// the station off the end, so musicLabel falls back to only the station after the last separator.
func TestSpotMusicLabelFallsBackToStation(t *testing.T) {
	previewFont(t)
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))

	if got, want := r.musicLabel("PLAYING", "Music Assistant  ·  YES 933"), "PLAYING · YES 933"; got != want {
		t.Errorf("musicLabel(compound) = %q, want %q", got, want)
	}
	if got, want := r.musicLabel("PLAYING", "Music Assistant"), "PLAYING · MUSIC ASSISTANT"; got != want {
		t.Errorf("musicLabel(plain) = %q, want %q", got, want)
	}
}

// On the Spot, a reading with temperature and no condition (#1039) renders the temperature centered
// without a stray cloud icon or "unknown" text on both the clock face and the weather face.
func TestSpotWeatherEmptyConditionRendersWithoutIcon(t *testing.T) {
	previewFont(t)

	iconImg := image.NewRGBA(image.Rect(0, 0, 120, 120))
	blank := append([]byte(nil), iconImg.Pix...)
	ir := newRoundRenderer(iconImg)
	for _, cond := range []string{"", "unknown", "unavailable"} {
		ir.weatherIcon(cond, 60, 60, 24)
		if !bytes.Equal(iconImg.Pix, blank) {
			t.Errorf("weatherIcon(%q) painted pixels on a blank canvas", cond)
		}
	}
	ir.weatherIcon("cloudy", 60, 60, 24)
	if bytes.Equal(iconImg.Pix, blank) {
		t.Error("weatherIcon(\"cloudy\") painted nothing")
	}

	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	drawSpot := func(s roundScene) []byte {
		img := image.NewRGBA(image.Rect(0, 0, side, side))
		faceState.set = false
		newRoundRenderer(img).draw(s)
		return img.Pix
	}

	clockNone := drawSpot(roundScene{now: at, phase: "idle", style: styleFacts{chosen: true}})
	clockTempOnly := drawSpot(roundScene{now: at, phase: "idle", style: styleFacts{chosen: true}, weather: home.Weather{Temp: "72°"}})
	clockUnknown := drawSpot(roundScene{now: at, phase: "idle", style: styleFacts{chosen: true}, weather: home.Weather{Condition: "unknown", Temp: "72°"}})
	clockCloudy := drawSpot(roundScene{now: at, phase: "idle", style: styleFacts{chosen: true}, weather: home.Weather{Condition: "cloudy", Temp: "72°"}})

	if bytes.Equal(clockTempOnly, clockNone) {
		t.Error("Spot clock with temperature and empty condition drew no temperature")
	}
	if !bytes.Equal(clockTempOnly, clockUnknown) {
		t.Error("Spot clock rendered unknown condition differently from empty condition")
	}
	if bytes.Equal(clockTempOnly, clockCloudy) {
		t.Error("Spot clock with empty condition matched cloudy rendering")
	}

	pageTempOnly := drawSpot(roundScene{now: at, phase: "idle", menuOpen: true, menuMode: modeWeather, weather: home.Weather{Temp: "72°"}})
	pageUnknown := drawSpot(roundScene{now: at, phase: "idle", menuOpen: true, menuMode: modeWeather, weather: home.Weather{Condition: "unknown", Temp: "72°"}})
	pageCloudy := drawSpot(roundScene{now: at, phase: "idle", menuOpen: true, menuMode: modeWeather, weather: home.Weather{Condition: "cloudy", Temp: "72°"}})
	pageEmpty := drawSpot(roundScene{now: at, phase: "idle", menuOpen: true, menuMode: modeWeather})

	if bytes.Equal(pageTempOnly, pageEmpty) {
		t.Error("Spot weather face with temperature and empty condition fell back to empty state")
	}
	if !bytes.Equal(pageTempOnly, pageUnknown) {
		t.Error("Spot weather face rendered unknown condition differently from empty condition")
	}
	if bytes.Equal(pageTempOnly, pageCloudy) {
		t.Error("Spot weather face with empty condition matched cloudy rendering")
	}
}
