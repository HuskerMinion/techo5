//go:build (dot && cannoli && brownie && laser) || (dot && lidar)

package all

// Boards with a Zigbee and Thread radio: the Echo 4th gen (laser) and the Echo Plus 2nd gen (lidar).
import _ "github.com/HuskerMinion/techo5/echod/internal/feature/zigbee"
