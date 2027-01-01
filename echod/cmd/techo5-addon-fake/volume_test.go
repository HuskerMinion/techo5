package main

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake takes volume.set, on a dot too, and keeps it in device.state.
func TestTheFakeTakesVolume(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	c, keys, _, done := fakeWith(t, `"volume.set","device.state"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	level, muted := 41, true
	if err := c.Call(ctx, addonapi.OpVolumeSet, addonapi.VolumeSet{Level: &level, Muted: &muted}, nil); err != nil {
		t.Fatal(err)
	}
	st, err := c.DeviceStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Volume != 0.4 || !st.SpeakerMuted {
		t.Errorf("volume %v, speaker muted %v; want 0.4 (step 12 of 30) and true", st.Volume, st.SpeakerMuted)
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
