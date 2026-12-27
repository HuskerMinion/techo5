//go:build linux && dot && cannoli && churro && !panel

package boot

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/btaudio"
)

func TestPhonePairingEndsPopSplash(t *testing.T) {
	if watchPhonePairing == nil {
		t.Fatal("missing Pop splash listener")
	}
	var bt btaudio.Feature
	stops := 0
	unsubscribe := stopOnPhonePairing(&bt, func() { stops++ })
	bt.Changed.Emit(btaudio.State{})
	if stops != 0 {
		t.Fatal("idle radio ended the splash")
	}
	bt.Changed.Emit(btaudio.State{Phone: true})
	if stops != 1 {
		t.Fatal("startup walk still hides pairing")
	}
	unsubscribe()
	bt.Changed.Emit(btaudio.State{Phone: true})
	if stops != 1 {
		t.Fatal("listener survived splash")
	}
}
