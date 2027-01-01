//go:build dot && cannoli && brownie && laser

package layout

const boardLaser = "laser"

// buildBoard is the Echo 4th gen (Fire OS's ro.product.device "laser") whatever the unit says: its build
// runs on nothing else. It is the Echo Dot 4th gen's build with board files of its own
// (-tags dot,cannoli,brownie,laser): the same MT8512, Amazon 4.9 kernel, HiFi DSP for the microphones'
// I2C bus, eTDM1/eTDM2 at 96 kHz, UL9, mute latch and buttons, with six microphones on two TLV320ADC5140s
// where the Dot 4 has four on one, two TAS5805Ms where it has one (both started by the one DLM stream, the
// kernel's machine driver; the Dot 4 plays through DL2), and twenty-four LEDs on two LP5036s where it has
// twelve.
func buildBoard() (board, model, name string) {
	return boardLaser, "Echo 4 (laser)", "Echo"
}

// Cannoli is whether this build is the Echo Dot 5th gen's family, which the Echo 4th gen's is.
func Cannoli() bool { return true }

// Brownie is whether this is the Echo Dot 4th gen's platform (MT8512, Linux 4.9), which the Echo 4th gen
// shares: true.
func Brownie() bool { return true }

// Churro is whether this is the Echo Pop 1st gen: never on this build.
func Churro() bool { return false }

// Lidar is whether this is the Echo Plus 2nd gen: never on this build.
func Lidar() bool { return false }
