package privacy

// Dimmer is a mute light with a range. The hardware lights it only while the microphones are cut, and keeps
// it faintly lit at the lowest level.
type Dimmer interface {
	// SetLevel takes a level from 0 to 1.
	SetLevel(level float64) error
}
