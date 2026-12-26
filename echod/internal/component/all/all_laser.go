//go:build dot && cannoli && brownie && laser

package all

// What only the Echo 4th gen has: its Zigbee and Thread radio.
import _ "github.com/HuskerMinion/techo5/echod/internal/feature/zigbee"
