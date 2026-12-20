//go:build dot && cannoli && !brownie && !churro && !laser

package all

// boardTemp is the Echo Dot 5th gen's Board temperature (near room) diagnostic sensor (#885).
func boardTemp() []string { return []string{"board_temperature"} }
