package addonhost

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// sound.tone (sound1, #927) reaches speaker.Player on every device, refuses a second add-on while
// one holds it, and clears the speaker's filters when the add-on stops, is removed, or loses the
// capability on reopen.
func TestHostSoundToneReachesSpeakerAndClears(t *testing.T) {
	t.Cleanup(func() { speaker.Get().SetAddonTone(nil) })
	speaker.Get().SetAddonTone(nil)

	r := newHostRig(t)
	r.h.startTone()

	grantFor := func(id string, caps []string) addons.APIGrant {
		return addons.APIGrant{
			ID:     id,
			UID:    uint32(os.Getuid()),
			Man:    catalog.Manifest{ID: id, Version: "0.1.0", Command: []string{id}, MemoryMB: 10, API: 1, Capabilities: caps},
			Agreed: catalog.Asks{Capabilities: caps},
			BinDir: r.root,
		}
	}

	p1, err := r.h.Open(grantFor("eq-one", []string{addonapi.CapSoundTone}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.h.Close("eq-one") })
	p2, err := r.h.Open(grantFor("eq-two", []string{addonapi.CapSoundTone}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.h.Close("eq-two") })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	c1, err := addonapi.Dial(ctx, p1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c1.Close() })
	c2, err := addonapi.Dial(ctx, p2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2.Close() })

	filters := []addonapi.ToneFilter{
		{FreqHz: 150, GainDB: 3.0, Q: 1.2},
		{FreqHz: 6000, GainDB: -2.5, Q: 2.0},
	}
	wantPeaks := []asp.Peak{
		{FreqHz: 150, GainDB: 3.0, Q: 1.2},
		{FreqHz: 6000, GainDB: -2.5, Q: 2.0},
	}
	if err := c1.SetTone(ctx, filters); err != nil {
		t.Fatalf("c1 SetTone: %v", err)
	}
	if got := speaker.Get().AddonTone(); !slices.Equal(got, wantPeaks) {
		t.Fatalf("speaker AddonTone = %+v, want %+v", got, wantPeaks)
	}
	if got := r.h.ToneOwner(); got != "eq-one" {
		t.Errorf("ToneOwner = %q, want eq-one", got)
	}

	// Second add-on is refused while eq-one holds sound.tone.
	if err := c2.SetTone(ctx, filters); addonapi.CodeOf(err) != addonapi.CodeBusy {
		t.Fatalf("c2 SetTone while held: err=%v, want CodeBusy", err)
	}

	// Stopping eq-one clears the speaker and lets eq-two take sound.tone.
	r.h.Close("eq-one")
	if got := speaker.Get().AddonTone(); len(got) != 0 {
		t.Fatalf("speaker AddonTone after Close = %+v, want empty", got)
	}

	f2 := []addonapi.ToneFilter{{FreqHz: 1000, GainDB: -4.0, Q: 1.5}}
	want2 := []asp.Peak{{FreqHz: 1000, GainDB: -4.0, Q: 1.5}}
	if err := c2.SetTone(ctx, f2); err != nil {
		t.Fatalf("c2 SetTone after eq-one stopped: %v", err)
	}
	if got := speaker.Get().AddonTone(); !slices.Equal(got, want2) {
		t.Fatalf("speaker AddonTone = %+v, want %+v", got, want2)
	}

	// Losing sound.tone on reopen (update) clears the speaker immediately.
	if _, err := r.h.Open(grantFor("eq-two", []string{addonapi.CapSound})); err != nil {
		t.Fatal(err)
	}
	if got := speaker.Get().AddonTone(); len(got) != 0 {
		t.Fatalf("speaker AddonTone after losing sound.tone = %+v, want empty", got)
	}

	// Reopen with sound.tone and verify Removed clears the speaker too.
	p2Again, err := r.h.Open(grantFor("eq-two", []string{addonapi.CapSoundTone}))
	if err != nil {
		t.Fatal(err)
	}
	c2Again, err := addonapi.Dial(ctx, p2Again)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2Again.Close() })
	if err := c2Again.SetTone(ctx, f2); err != nil {
		t.Fatalf("c2Again SetTone: %v", err)
	}
	r.h.Removed("eq-two")
	if got := speaker.Get().AddonTone(); len(got) != 0 {
		t.Fatalf("speaker AddonTone after Removed = %+v, want empty", got)
	}
}
