//go:build dot && (donut || lidar)

package bluetooth

// pairable is nothing: the Echo Dot 3rd gen, the Echo Input and the Echo Plus 2nd gen make no connections.
const pairable = 0

// openCentral is nil on the Echo Dot 3rd gen, the Echo Input and the Echo Plus 2nd gen, whose proxy makes no
// connections: lending them there is untested, and their bluetoothd is not started for it. That goes by the
// build and not by the board, since a Dot 3rd gen whose product id cannot be read runs as a Dot 2nd gen.
var openCentral func(func(string, uint16, []byte), func(string)) (central, error)
