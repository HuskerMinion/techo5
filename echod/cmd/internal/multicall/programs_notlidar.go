//go:build !(linux && dot && lidar)

package multicall

// Only the Echo Plus 2nd gen has programs of its own (programs_lidar.go).
var boardNames []string
