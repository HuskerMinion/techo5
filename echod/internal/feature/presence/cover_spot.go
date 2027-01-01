//go:build spot

package presence

// The Echo Spot's camera sees a hand on the lens in one of two ways, measured on a Spot on 2026-12-21
// (recordings kept off the repository).
//
// With the round screen bright beside it, the hand is lit: brighter than the room and very smooth
// (roughness 0.01 to 0.05, in a room of 0.07), but it keeps the shading of the room's picture, likeness 0.2
// to 0.77. So it is judged by the room's own roughness, coverVsRoom, and by coverLit: a room just after
// a light came on reads 0.09 to 0.12.
//
// In an ordinary lit room the hand takes the light away: the brightness falls from about 66 to between
// 1 and 16, and what is left is noise, not smooth at all. That is coverDark (darkCover in gesture.go).
// All eight such covers were seen, three of them with the screen at 10%. A cover of ten seconds, leaning
// in, a wave, taps, swipes, two light switches and a hand held 10 cm away were not: the brightest square
// was 3 to 29 under a hand on the lens, 42 and up under the one 10 cm away, and over 130 with the light
// out. In a dark room a cover cannot be seen, in a dim one it may not be, and a light put out for a few
// seconds in a room where nothing else shines could count.
const (
	coverVsRoom = 0.6
	coverLit    = 0.06
	coverOdd    = 1.5 // seconds the picture is not the room before it is taken for a new one

	coverDark        = 0.5  // share of the room's brightness under which the picture has gone dark
	coverDarkRoom    = 20.0 // a room darker than this has no light for a hand to take
	coverDarkBack    = 0.6  // likeness at which the room is back
	coverDarkLongest = 5.0  // seconds; covers meant as one to two seconds took up to 4.5
	coverDarkSettle  = 3.0  // seconds the exposure may take after a hand
)
