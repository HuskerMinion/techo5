package addonhost

import (
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
	"github.com/HuskerMinion/techo5/echod/internal/feature/api"
	featbuttons "github.com/HuskerMinion/techo5/echod/internal/feature/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/ring"
	"github.com/HuskerMinion/techo5/echod/internal/feature/video"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Button claims ("claim1") on this device: a press of the action button an add-on claimed is left to
// it (buttons.ClaimLast), so the conversation, the setup page, the radio and Bluetooth pairing stand back,
// except where the device is waiting for that press itself (busyFor).

// The device's state the claims look at; variables so the tests can stand in for them.
var (
	callUp = func() bool {
		p := phone.Get().State().Phase
		return p == phone.Ringing || p == phone.Dialing || p == phone.Talking
	}
	ringSounding  = ring.IsSounding
	turnRunning   = func() bool { return voice.Get().Busy() }
	micInUse      = voice.MicTaken
	pressOwned    = voice.PressOwned
	soundPlaying  = func() bool { return speaker.Sound().Busy() }
	videoPlaying  = video.Running
	musicPlaying  = func() bool { return media.Get().Audible() }
	lightHeld     = func() bool { _, _, ok := alarm.Get().WakeHold(time.Now()); return ok }
	wifiWaiting   = buttons.Awaited
	haConnected   = func() bool { return api.Get().Connected() }
	claimedByThis = func(h *Host, button, press string) string { return h.srv.ClaimedBy(button, press) }
)

// busyFor names what on the device the press is for, or "" when nothing is waiting for it and an add-on
// may have it. A call is answered and hung up with the button, a ringing alarm stopped; a running turn
// or an announcement is ended by a press, as is talking through a camera or recording takes; the setup
// page, a house word or first run may be waiting for a press to let someone in, and Wi-Fi setup over
// Bluetooth for one to let the phone in. A press with nothing playing lets go of the wake light an alarm
// left on; with music playing it would pause that and leave the light (voice.Stop), so it is not for the
// light then, and no other press is at any time. A hold reaches the setup page, and without Home
// Assistant there is no other way to it, so it is the device's then.
func busyFor(e buttons.Event, press string) string {
	switch {
	case callUp():
		return "a call"
	case ringSounding():
		return "a ringing alarm or timer"
	case pressOwned():
		return "the setup page waiting for a press"
	case wifiWaiting(e):
		return "Wi-Fi setup over Bluetooth waiting for a press"
	case micInUse():
		return "the microphones in use"
	case turnRunning():
		return "a turn"
	case soundPlaying():
		return "an announcement"
	case videoPlaying():
		return "a video"
	case press == addonapi.PressPress && lightHeld() && !musicPlaying():
		return "the wake light left on"
	case (press == addonapi.PressHold || press == addonapi.PressLong) && !haConnected():
		return "no Home Assistant connection"
	}
	return ""
}

// claimant is the add-on a press is left to, or "".
func (h *Host) claimant(e buttons.Event) string {
	if e.Name != buttons.Action {
		return ""
	}
	button, press, ok := featbuttons.Reported(e)
	if !ok {
		return ""
	}
	id := claimedByThis(h, button, press)
	if id == "" {
		return ""
	}
	if why := busyFor(e, press); why != "" {
		slog.Debug("add-on claim stands back", "addon", id, "press", press, "for", why)
		return ""
	}
	return id
}

// addonClaimed is the claim the host registers with buttons.ClaimLast: the add-on e is left to, or "".
func (h *Host) addonClaimed(e buttons.Event) string {
	if e.Name != buttons.Action || !h.srv.AnyClaims() {
		return ""
	}
	return h.claimant(e)
}

// startClaims registers the add-ons' claims on the buttons, behind everything on the device that takes a
// press (the sign-in on a Dot, the panel's Back).
func (h *Host) startClaims() {
	buttons.ClaimLast(h.addonClaimed)
}
