//go:build octave

package layout

// Octave is whether this is the Echo Studio (1st gen): MT8516 with Amazon's 4.4 kernel, a
// seven-microphone FPGA capture path and an LP5036 ring. Its build (-tags dot,octave) runs on nothing
// else (board_octave.go).
func Octave() bool { return true }
