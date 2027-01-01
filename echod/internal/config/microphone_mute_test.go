package config

import "testing"

// A mute by the button, saved on a kernel that can tell, is forgotten when a kernel that cannot unmutes.
func TestUnmutingForgetsAMuteByTheButton(t *testing.T) {
	st := load(t)
	w := st.Set().Microphone()
	if err := w.MuteState(true, true); err != nil {
		t.Fatal(err)
	}
	if err := w.Muted(true); err != nil || !st.Get().Microphone.MutedByButton {
		t.Fatalf("still muted, but the button was forgotten (%v)", err)
	}
	if err := w.Muted(false); err != nil || st.Get().Microphone.MutedByButton {
		t.Fatalf("unmuted, but the button's mute was kept (%v)", err)
	}
}
