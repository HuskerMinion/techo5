//go:build !(dot && cannoli && brownie && laser)

package setup

import "net/http"

// The Zigbee and Thread radio is the Echo 4th gen's alone (zigbee_laser.go): no section anywhere else.
func zigbeeSection(http.ResponseWriter, string) {}
