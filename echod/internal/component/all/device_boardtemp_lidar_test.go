//go:build dot && lidar

package all

// boardTemp is the Echo Plus 2nd gen's own sensors (feature/diag/sensors_lidar.go): three board
// temperatures, and the light sensor's two counts in place of lux.
func boardTemp() []string {
	return []string{"ambient_light_visible", "ambient_light_ir",
		"board_temperature_tmp108_0_0048", "board_temperature_tmp112_2_0048", "board_temperature_tmp108_2_004a"}
}
