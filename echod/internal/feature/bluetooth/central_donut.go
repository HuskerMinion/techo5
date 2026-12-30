//go:build dot && donut

package bluetooth

// pairable is nothing: the Echo Dot 3rd gen and the Echo Input make no connections.
const pairable = 0

// openCentral is nil on the Echo Dot 3rd gen and the Echo Input, whose proxy makes no connections: lending
// them there is untested, and their bluetoothd is not started for it. That goes by the build and not by the
// board, since a Dot 3rd gen whose product id cannot be read runs as a Dot 2nd gen.
var openCentral func(func(string, uint16, []byte), func(string)) (central, error)
