//go:build spot

package dashboard

// hasTiles is false on the Spot: its round screen draws a single column of tiles either way.
const hasTiles = false

// hasRooms is whether the On-device dashboard layout setting is offered, and Rooms drawn: on the Spot,
// whose round screen shows a room at a time.
const hasRooms = true

// screenWidth is the Spot's screen's width: as wide as a picture that may fill it is kept.
const screenWidth = 480
