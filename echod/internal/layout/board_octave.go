//go:build dot && octave

package layout

// buildBoard is the Echo Studio 1st gen (codename octave, MediaTek MT8516 on Amazon's 4.4 kernel)
// whatever the unit says: its build (-tags dot,octave) runs on nothing else. The stock device tree
// still names it (amzn,octave-*, which detectBoard reads), but the build tag settles it on its own, so
// the board is known even where there is no device tree to read (a test machine, a bare image).
func buildBoard() (board, model, name string) { return boardInfo(boardOctave) }

// Cannoli is whether this is the Echo Dot 5th gen's family: never on octave.
func Cannoli() bool { return false }

// Brownie is whether this is the Echo Dot 4th gen: never on octave.
func Brownie() bool { return false }

// Churro is whether this is the Echo Pop 1st gen: never on octave.
func Churro() bool { return false }

// Lidar is whether this is the Echo Plus 2nd gen: never on octave.
func Lidar() bool { return false }
