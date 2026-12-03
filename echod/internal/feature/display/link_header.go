//go:build !dot && !spot

package display

// micOffSaid is whether the header's pill says the microphone is off in this frame: muted, and the
// pill wanted, or muted in a way no light shows (scene.unlitMute), which the switch cannot leave to a
// light that is out.
func (s scene) micOffSaid() bool { return s.muted && (micOffPillShown() || s.unlitMute) }

// headerLine is what the pill at the top of the page says: the microphone off unless Show Microphone
// off leaves it to the mute light (mic_off_pill.go), what the device has lost, or both. Empty is no pill.
func headerLine(s scene) string {
	var line string
	if s.micOffSaid() {
		line = tr("microphone_off")
	}
	var lost string
	switch s.linkDown {
	case linkNoWifi:
		lost = tr("no_wifi")
	case linkNoHome:
		lost = tr("no_home_assistant")
	case linkPortal:
		// Not over the sign-in page itself, which says it better.
		if s.portal == nil {
			lost = tr("portal_sign_in_needed")
		}
	}
	switch {
	case line != "" && lost != "":
		return line + "  ·  " + lost
	case lost != "":
		return lost
	}
	return line
}
