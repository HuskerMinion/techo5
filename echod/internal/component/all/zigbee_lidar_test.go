//go:build dot && lidar

package all

// zigbeeRadio is the Echo Plus 2nd gen's Zigbee and Thread radio (feature/zigbee): its switch, its
// protocol, which only this radio is asked for, and its state.
func zigbeeRadio() []string {
	return []string{"zigbee_thread_radio", "radio_protocol", "zigbee_thread_radio_state"}
}
