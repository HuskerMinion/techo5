package improv

import "github.com/HuskerMinion/techo5/echod/internal/lib/hook"

// Phase is where an offer asked for on the screen is.
type Phase int

const (
	Off         Phase = iota // not offered
	Starting                 // asked for, not up yet
	Waiting                  // offered, waiting for a network to be sent
	Joining                  // joining the network sent
	Failed                   // that network did not join; still offered
	Joined                   // on the network sent
	Unavailable              // this device could not offer it
)

// Status is what a screen shows of an offer.
type Status struct {
	Phase Phase
	Name  string // what the phone lists the device as
	SSID  string // the network being joined
	Lit   bool   // the on half of a blink, for Identify: which screen is the one listed
}

// Changed fires when Status does, for the screen to draw again.
var Changed hook.Hook[struct{}]
