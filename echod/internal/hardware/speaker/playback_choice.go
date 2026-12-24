//go:build !panel

package speaker

// playChoice is what namedPlayback decides about the playback PCM lookup.
type playChoice int

const (
	playLegacy playChoice = iota // use the board's own (4.9) card, device and DRAM hold
	playFound                    // use the named front end that was found (namedPlaybackCard)
	playNone                     // a mainline card with no playback stream: stay silent
	playError                    // the lookup itself failed on a kernel that should have worked
)

// The cards whose playback front end openDevice finds by name.
const (
	cronosCardID   = "mt8163cronos"
	checkersCardID = "mt8163checkers"
	rookCardID     = "mt8163rook"
	crownCardID    = "mt8163crown"
)

// namedPlaybackCard is the id of the card whose "MultiMedia1_Playback" openDevice finds by name, and
// whether the kernel is mainline, or empty where the board's own card and device are used. The 2nd gen
// Show 5 looks on either kernel (only 6.18 names its card mt8163cronos); the Echo Spot only on 6.18,
// where its card is mt8163rook and the playback is hw:0,0 (on 4.9 it is device 23, with the DRAM hold).
// The 1st gen Show 5 likewise only on 6.18, where its card is mt8163checkers (tools/linux/mt8163/kernel),
// and the 1st gen Show 8, where it is mt8163crown.
func namedPlaybackCard(board string, cronosMainline, checkersMainline, spotMainline, crownMainline bool) (string, bool) {
	switch {
	case board == "cronos":
		return cronosCardID, cronosMainline
	case board == "checkers" && checkersMainline:
		return checkersCardID, true
	case board == "rook" && spotMainline:
		return rookCardID, true
	case board == "crown" && crownMainline:
		return crownCardID, true
	}
	return "", false
}

// namedPlayback maps the lookup of a named playback front end (namedPlaybackCard) to what openDevice
// does. On a mainline kernel a missing card, or a card with no playback stream (the 6.18 Show 5's card
// is capture-only), is playNone, never the 4.9 branch. On 4.9 nothing changes: found uses it, an error stays an error.
func namedPlayback(mainline, found bool, err error) playChoice {
	if mainline {
		if found && err == nil {
			return playFound
		}
		return playNone
	}
	if err != nil {
		return playError
	}
	if found {
		return playFound
	}
	return playLegacy
}
