//go:build dot && cannoli && churro

package layout

const boardChurro = "churro"

// buildBoard is the Echo Pop 1st gen (Fire OS's ro.product.device "churro") whatever the unit says: its
// build runs on nothing else. It is layered on the Echo Dot 5th gen's (-tags dot,cannoli,churro), as the
// Echo Dot 4th gen's is: the same MT8519 audio front end (UL9 capture, DL2 playback), mainline TI
// converters, LED driver family and CPLD mute latch, on Linux 6.18. Where the two differ, a file of its
// own says so.
func buildBoard() (board, model, name string) {
	return boardChurro, "Echo Pop (churro)", "Echo Pop"
}

// Cannoli is whether this build is the Echo Dot 5th gen's family, which the Echo Pop's is.
func Cannoli() bool { return true }

// Brownie is whether this is the Echo Dot 4th gen: never on this build.
func Brownie() bool { return false }

// Churro is whether this is the Echo Pop 1st gen: always, on its own build.
func Churro() bool { return true }

// Laser is whether this is the Echo 4th gen, which has a build of its own (board_laser.go): never here.
func Laser() bool { return false }
