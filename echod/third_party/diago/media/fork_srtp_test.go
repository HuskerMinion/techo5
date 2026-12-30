// techo5: regression test for the SRTP state kept by Fork.

package media

import (
	"net"
	"testing"

	"github.com/emiago/diago/media/sdp"
)

func newSecureSession(t *testing.T) *MediaSession {
	t.Helper()
	s := &MediaSession{
		Codecs:    []Codec{CodecAudioUlaw, CodecAudioAlaw},
		Mode:      sdp.ModeSendrecv,
		SecureRTP: 1,
		Laddr:     net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)},
	}
	if err := s.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// An answer that comes twice, in a 183 for early media and then in the 200, is applied once to the
// session and once to its fork (as DialogMedia.checkEarlyMedia does). The fork must still have the
// SRTP keys the offer was made with.
func TestForkKeepsSDESForTheFinalAnswer(t *testing.T) {
	caller, callee := newSecureSession(t), newSecureSession(t)

	offer := caller.LocalSDP()
	if err := callee.RemoteSDP(offer); err != nil {
		t.Fatalf("callee RemoteSDP(offer): %v", err)
	}
	answer := callee.LocalSDP()

	// The 183.
	if err := caller.RemoteSDP(answer); err != nil {
		t.Fatalf("RemoteSDP(183 answer): %v", err)
	}
	if caller.localCtxSRTP == nil || caller.remoteCtxSRTP == nil {
		t.Fatal("no SRTP contexts after the 183")
	}

	// The 200, on the fork.
	fork := caller.Fork()
	if err := fork.RemoteSDP(answer); err != nil {
		t.Fatalf("fork RemoteSDP(200 answer): %v", err)
	}
	if fork.localCtxSRTP != caller.localCtxSRTP {
		t.Error("fork does not encrypt with the key that was offered")
	}
	if fork.remoteCtxSRTP == nil {
		t.Error("fork has no context to decrypt the far end")
	}
}
