package nearest

import (
	"fmt"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/announce"
)

// A house of 19 tells every other device about a wake word: at the old bound of 16 the three named last
// were never told, and answered the same word as the device that heard it better.
func TestCapPeersTellsAWholeHouse(t *testing.T) {
	peers := make([]announce.Peer, 19)
	for i := range peers {
		peers[i] = announce.Peer{Name: fmt.Sprintf("device %02d", i)}
	}
	if got := capPeers(peers); len(got) != 19 || got[18].Name != "device 18" {
		t.Fatalf("a house of 19 told %d devices, want all 19", len(got))
	}
	many := make([]announce.Peer, maxPeers+5)
	for i := range many {
		many[i] = announce.Peer{Name: fmt.Sprintf("device %03d", i)}
	}
	if got := capPeers(many); len(got) != maxPeers {
		t.Fatalf("%d peers told %d, want the bound %d", len(many), len(got), maxPeers)
	}
}
