//go:build !panel

package all

// ifTabletReads: not a panel, so every diagnostic is offered whatever the machine (device_panel_test.go).
var ifTabletReads []string
