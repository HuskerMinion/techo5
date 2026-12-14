//go:build !panel

package speaker

// playChoice is what cronosPlayback decides about the playback PCM lookup.
type playChoice int

const (
	playLegacy playChoice = iota // use the board's own (4.9) card, device and DRAM hold
	playFound                    // use the mt8163cronos front end that was found
	playNone                     // mainline cronos with no playback stream: stay silent
	playError                    // the lookup itself failed on a kernel that should have worked
)

// cronosPlayback maps the lookup of the mt8163cronos playback front end to what openDevice does. On a
// mainline kernel a missing card, or a card with no playback stream (the 6.18 card is capture-only),
// is playNone, never the 4.9 branch. On 4.9 nothing changes: found uses it, an error stays an error.
func cronosPlayback(mainline, found bool, err error) playChoice {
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
