//go:build !dot && !spot

package display

// micOffSaid is whether the header's pill says the microphone is off in this frame: muted, and the
// pill wanted, or muted in a way no light shows (scene.unlitMute), which the switch cannot leave to a
// light that is out.
func (s scene) micOffSaid() bool { return s.muted && (micOffPillShown() || s.unlitMute) }

// addonMicShown is whether the header's pill shows the small add-on listening mark (mic1): an
// add-on is receiving room audio, and the microphones are not muted.
func (s scene) addonMicShown() bool { return s.addonListening && !s.muted }

// headerShown is whether the header's pill is drawn at all in this frame: text (microphone off or a
// lost link), the add-on listening mark, or both.
func (s scene) headerShown() bool { return headerLine(s) != "" || s.addonMicShown() }

// headerPillWidth is the full pixel width of the header's pill for s, or 0 when no pill is drawn.
// Used by headerAt, micPillRight and addonPillAt so every collision check matches the drawn pill.
func (r *renderer) headerPillWidth(s scene) int {
	line := headerLine(s)
	pad := r.s(14)
	switch {
	case line == "" && !s.addonMicShown():
		return 0
	case line == "":
		return r.s(36)
	case s.addonMicShown():
		return r.s(14) + r.s(8) + r.width(r.tiny, line) + 2*pad
	default:
		return r.width(r.tiny, line) + 2*pad
	}
}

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
