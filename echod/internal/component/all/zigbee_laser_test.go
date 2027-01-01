//go:build dot && cannoli && brownie && laser

package all

// zigbeeRadio is the Echo 4th gen's Zigbee and Thread radio (feature/zigbee): its switch and its state.
func zigbeeRadio() []string { return []string{"zigbee_thread_radio", "zigbee_thread_radio_state"} }
