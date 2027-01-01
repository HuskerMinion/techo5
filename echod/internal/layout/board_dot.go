//go:build dot && !cannoli && !lidar && !iris && !octave

package layout

// buildBoard is the board this unit is, read off it (detectBoard): the Dot's build serves the Echo Dot
// 2nd gen, the Echo 2nd gen, the Echo Dot 3rd gen and the Echo Input. The Echo Studio has a build of
// its own (board_octave.go), so it is not served here.
func buildBoard() (board, model, name string) { return boardInfo(detectBoard()) }

// Cannoli is whether this is the Echo Dot 5th gen, which has a build of its own (board_cannoli.go):
// never on this one.
func Cannoli() bool { return false }

// Brownie is whether this is the Echo Dot 4th gen, which has a build of its own (board_brownie.go):
// never on this one.
func Brownie() bool { return false }

// Churro is whether this is the Echo Pop 1st gen, which has a build of its own (board_churro.go): never
// on this one.
func Churro() bool { return false }

// Lidar is whether this is the Echo Plus 2nd gen, which has a build of its own (board_lidar.go): never
// on this one.
func Lidar() bool { return false }
