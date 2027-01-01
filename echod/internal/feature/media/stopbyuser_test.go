package media

import "testing"

// Somebody stopping the music (the action button, the assistant) stops a remote carrying it too, as
// the screen's Stop does, and counts once.
func TestStopByUserReachesRemote(t *testing.T) {
	p := Get()
	claim := p.External()
	p.RemoteState("playing")
	t.Cleanup(func() {
		p.LetGo(claim)
		p.RemoteGone()
	})
	var sent []Transport
	cancel := p.OnTransport.Listen(func(tr Transport) { sent = append(sent, tr) })
	defer cancel()
	before := p.StopCount()
	p.StopByUser()
	if len(sent) != 1 || sent[0] != TransportStop {
		t.Fatalf("remote was asked %v, want TransportStop", sent)
	}
	if p.StopCount() != before+1 {
		t.Fatalf("stops counted %d, want 1", p.StopCount()-before)
	}
}
