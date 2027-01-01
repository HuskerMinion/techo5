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
		checkersMainline             bool
		crownMainline                bool
	}{
		{"cronos", false, false, cronosCardID, false, false, false},
		{"cronos", true, false, cronosCardID, true, false, false},
		{"rook", false, true, rookCardID, true, false, false},
		{"rook", false, false, "", false, false, true},
		{"athena", false, false, "", false, false, true},
		{"biscuit", false, false, "", false, false, false},
		{"checkers", false, false, "", false, false, true},
		{"checkers", false, false, checkersCardID, true, true, false},
		{"cronos", false, false, cronosCardID, false, true, true},
		{"crown", false, false, crownCardID, true, false, true},
		{"crown", true, true, "", false, true, false},
	} {
		id, mainline := namedPlaybackCard(c.board, c.cronosMainline, c.checkersMainline, c.spotMainline, c.crownMainline)
		if id != c.id || mainline != c.mainline {
			t.Errorf("namedPlaybackCard(%q, %v, %v, %v, %v) = %q, %v; want %q, %v",
				c.board, c.cronosMainline, c.checkersMainline, c.spotMainline, c.crownMainline, id, mainline, c.id, c.mainline)
		}
	}
	if cronosCardID != "mt8163cronos" || rookCardID != "mt8163rook" || checkersCardID != "mt8163checkers" || crownCardID != "mt8163crown" {
		t.Errorf("card ids are %q, %q, %q and %q", cronosCardID, rookCardID, checkersCardID, crownCardID)
	}
}
