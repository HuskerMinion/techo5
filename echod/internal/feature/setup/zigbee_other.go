//go:build !(dot && cannoli && brownie && laser) && !(dot && lidar)

package setup

import "net/http"

// The Zigbee and Thread radio is only on boards with a radio (zigbee_laser.go): no section anywhere else.
func zigbeeSection(http.ResponseWriter, string) {}
