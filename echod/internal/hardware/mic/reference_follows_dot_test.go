//go:build dot && !donut && !cannoli && !lidar && !iris && !octave

package mic

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/echoref"
)

// The Echo Dot 2's loopback follows its speaker; the Echo 2nd gen's software reference does not, nor
// does anything else reading the software reference.
func TestDotReferenceFollowsTheSpeakerWithoutTheSoftwareReference(t *testing.T) {
	was := echoref.InUse()
	defer echoref.Use(was)

	echoref.Use(false)
	if got, want := boardReferenceFollows(), !layout.Radar(); got != want {
		t.Errorf("the card's loopback: got %v, want %v", got, want)
	}
	echoref.Use(true)
	if boardReferenceFollows() {
		t.Error("the software reference counts as following the speaker")
	}
}
