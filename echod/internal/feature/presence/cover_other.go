//go:build !spot && !dot

package presence

// coverVsRoom is the Echo Spot's (cover_spot.go): the other cameras go by coverSmooth.
const (
	coverVsRoom = 0.0
	coverLit    = 0.0
	coverOdd    = 0.0
)

const (
	coverDark        = 0.0  // share of the room's brightness under which the picture has gone dark
	coverDarkRoom    = 20.0 // a room darker than this has no light for a hand to take
	coverDarkBack    = 0.6  // likeness at which the room is back
	coverDarkLongest = 5.0  // seconds
	coverDarkSettle  = 3.0  // seconds the exposure may take after a hand
)
