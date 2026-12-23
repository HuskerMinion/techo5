//go:build !panel

package speaker

import "testing"

// The playback is found by name on the 2nd gen Show 5 on either kernel and on the Echo Spot on 6.18
// only; on the Spot's 4.9 and every other board the board's own device is used. The kernel flags are
// passed in, since a test host on a non-4.x kernel would read as mainline.
func TestNamedPlaybackCard(t *testing.T) {
	for _, c := range []struct {
		board                        string
		cronosMainline, spotMainline bool
		id                           string
		mainline                     bool
	}{
		{"cronos", false, false, cronosCardID, false},
		{"cronos", true, false, cronosCardID, true},
		{"rook", false, true, rookCardID, true},
		{"rook", false, false, "", false},
		{"athena", false, false, "", false},
		{"biscuit", false, false, "", false},
	} {
		id, mainline := namedPlaybackCard(c.board, c.cronosMainline, c.spotMainline)
		if id != c.id || mainline != c.mainline {
			t.Errorf("namedPlaybackCard(%q, %v, %v) = %q, %v; want %q, %v",
				c.board, c.cronosMainline, c.spotMainline, id, mainline, c.id, c.mainline)
		}
	}
	if cronosCardID != "mt8163cronos" || rookCardID != "mt8163rook" {
		t.Errorf("card ids are %q and %q", cronosCardID, rookCardID)
	}
}
