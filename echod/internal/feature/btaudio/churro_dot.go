//go:build linux && dot

package btaudio

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// isChurro is the Echo Pop on TECHO5's 6.18 kernel: the kernel's own btmtksdio drives its MT7663, the
// same chip as athena on mainline, with Secure Connections off for good (techo5-bt's bluetoothd config).
func isChurro() bool { return layout.Churro() }

// isLidar is the Echo Plus 2nd gen: its MT7668 is on the kernel's own btmtksdio too, and techo5-bt starts
// bluetoothd with Secure Connections off there as well.
func isLidar() bool { return layout.Lidar() }
