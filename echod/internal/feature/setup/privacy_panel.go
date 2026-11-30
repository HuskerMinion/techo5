//go:build panel

package setup

// sshHere and cameraWebHere are false on a TECHO5 Panel: an app cannot run an SSH server for the
// tablet, and the tablet's camera is Android's, so neither has a switch anywhere (security's
// sshAvailable and cameraPage). notHereWhy says so on the setup page: the key of its words.
const (
	sshHere       = false
	cameraWebHere = false

	notHereWhy = "web_privacy_panel_not_here"
)
