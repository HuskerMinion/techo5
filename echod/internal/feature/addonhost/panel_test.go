package addonhost

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type fakePanelDisplay struct {
	mu       sync.Mutex
	events   []string
	taken    []string
	revoked  []string
	released []string
}

func (f *fakePanelDisplay) TakePanel(id string, _ uint32) (addonapi.PanelLease, error) {
	f.mu.Lock()
	f.taken = append(f.taken, id)
	f.events = append(f.events, "take:"+id)
	f.mu.Unlock()
	return addonapi.PanelLease{Kind: addonapi.PanelFBDev, Device: "/dev/fb0", Width: 960, Height: 480, Rotation: 90}, nil
}

func (f *fakePanelDisplay) RevokePanel(id string) {
	f.mu.Lock()
	f.revoked = append(f.revoked, id)
	f.events = append(f.events, "revoke:"+id)
	f.mu.Unlock()
}

func (f *fakePanelDisplay) ReleasePanel(id string) {
	f.mu.Lock()
	f.released = append(f.released, id)
	f.events = append(f.events, "release:"+id)
	f.mu.Unlock()
}

func (f *fakePanelDisplay) SuspendPanelForVideo(id string, allow func() bool) error {
	f.mu.Lock()
	if allow != nil && !allow() {
		f.mu.Unlock()
		return fmt.Errorf("suspend denied for %s", id)
	}
	f.events = append(f.events, "suspend:"+id)
	f.mu.Unlock()
	return nil
}

func (f *fakePanelDisplay) ResumePanelFromVideo(id string, allow func() bool) {
	f.mu.Lock()
	if allow != nil && !allow() {
		f.mu.Unlock()
		return
	}
	f.events = append(f.events, "resume:"+id)
	f.mu.Unlock()
}

func (f *fakePanelDisplay) PanelVideoSuspendedFor(string) bool {
	return true
}

func TestPanelButtonsActionBackAndVolumeEscape(t *testing.T) {
	skipWithoutAddons(t)
	proc := t.TempDir()
	oldProc := panelProcDir
	t.Cleanup(func() { panelProcDir = oldProc })
	panelProcDir = proc

	r := newHostRig(t)
	r.g.UID = 30001
	r.h.srv.PeerUID = func(net.Conn) (uint32, error) { return 30001, nil }
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, addonapi.CapScreen, addonapi.CapPanel)
	r.g.Agreed.Capabilities = append(r.g.Agreed.Capabilities, addonapi.CapScreen, addonapi.CapPanel)
	d := &display{}
	pd := &fakePanelDisplay{}
	r.h.SetScreen(d)
	r.h.SetPanel(pd)

	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	c, err := addonapi.Dial(sctx(t), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	ch := c.WatchPanel()

	// Action is not claimed while no add-on owns the panel.
	if r.h.actionClaimed(buttons.Event{Name: buttons.Action, Kind: buttons.Tap}) {
		t.Fatal("Action tap claimed with no panel owner")
	}

	r.h.Asked("meals")
	_, err = c.PanelTake(sctx(t))
	if !hasScreen() {
		if addonapi.CodeOf(err) != addonapi.CodeUnavailable {
			t.Fatalf("PanelTake on dot: %v, want unavailable", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("PanelTake: %v", err)
	}
	<-ch // active: true

	// Short tap of Action is claimed and delivered as Back; Hold is left for voice.
	if !r.h.actionClaimed(buttons.Event{Name: buttons.Action, Kind: buttons.Tap}) {
		t.Fatal("Action tap not claimed while panel owned")
	}
	if r.h.actionClaimed(buttons.Event{Name: buttons.Action, Kind: buttons.Hold}) {
		t.Fatal("Action hold must not be claimed")
	}
	r.h.buttonEvent(buttons.Event{Name: buttons.Action, Kind: buttons.Tap})
	ev := <-ch
	if ev.Event != addonapi.EventPanelKey || ev.Key.Key != addonapi.PanelKeyBack {
		t.Fatalf("Action tap event = %+v, want back", ev)
	}

	// Holding both Volume Up and Volume Down for 5s ends the panel lease with reason "buttons".
	t0 := time.Now()
	now := t0
	oldPressed, oldNow, oldChime := volumePressed, buttonNow, buttonChime
	t.Cleanup(func() { volumePressed, buttonNow, buttonChime = oldPressed, oldNow, oldChime })
	chimed := 0
	volumePressed = func(buttons.Name) (bool, time.Time) { return true, t0 }
	buttonNow = func() time.Time { return now }
	buttonChime = func() { chimed++ }

	now = t0.Add(volumeReleaseHold)
	r.h.buttonEvent(buttons.Event{Name: buttons.VolumeUp, Kind: buttons.Repeat})

	ev = <-ch
	if ev.Event != addonapi.EventPanelState || ev.State.Active || ev.State.Reason != addonapi.PanelReasonButtons {
		t.Fatalf("volume escape event = %+v", ev)
	}
	if chimed != 1 || r.h.Occupying() != "" {
		t.Fatalf("chimed=%d occupying=%q", chimed, r.h.Occupying())
	}
	pd.mu.Lock()
	evs := slices.Clone(pd.events)
	pd.mu.Unlock()
	if !slices.Equal(evs, []string{"take:meals", "revoke:meals", "release:meals"}) {
		t.Fatalf("panel events = %v, want take -> revoke -> release", evs)
	}
}

func TestPanelAudioScalingDuckingAndQuietHours(t *testing.T) {
	quiet := false
	pa := newPanelAudio(func() bool { return quiet })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	in := []int16{10000, -10000, 4000, -4000}
	if !pa.writeSamples(ctx, in) {
		t.Fatal("writeSamples failed")
	}
	out := make([]int16, 4)
	pa.Render(0, out)
	if out[0] != 10000 || out[1] != -10000 || out[2] != 4000 || out[3] != -4000 {
		t.Fatalf("unity render = %v", out)
	}

	// Ducking attenuates (-6 dB ~ 0.501).
	pa.Duck(-6)
	if !pa.writeSamples(ctx, []int16{10000, -10000}) {
		t.Fatal("writeSamples failed")
	}
	out = make([]int16, 2)
	pa.Render(2, out)
	if out[0] <= 4900 || out[0] >= 5100 || out[1] >= -4900 || out[1] <= -5100 {
		t.Fatalf("ducked render = %v, want ~±5011", out)
	}
	pa.Duck(0)

	// Quiet hours output silence while still draining the ring so writers never block.
	quiet = true
	if !pa.writeSamples(ctx, []int16{8000, -8000}) {
		t.Fatal("writeSamples failed")
	}
	pa.Render(3, out)
	if out[0] != 0 || out[1] != 0 {
		t.Fatalf("quiet-hours render = %v, want silence", out)
	}
	pa.mu.Lock()
	rem := pa.count
	pa.mu.Unlock()
	if rem != 0 {
		t.Fatalf("ring count = %d, want 0 (drained during quiet hours)", rem)
	}

	// End-to-end runPanelAudio drains raw S16_LE bytes cleanly.
	oldAttach, oldDetach := attachPanelAudio, detachPanelAudio
	t.Cleanup(func() { attachPanelAudio, detachPanelAudio = oldAttach, oldDetach })
	attached, detached := 0, 0
	attachPanelAudio = func(*panelAudio) { attached++ }
	detachPanelAudio = func(*panelAudio) { detached++ }

	// Opening audio.sock without sending PCM does not attach or interrupt active background audio.
	var empty bytes.Buffer
	runPanelAudio(ctx, "meals", &empty, func() bool { return false }, 0, nil)
	if attached != 0 || detached != 0 {
		t.Fatalf("idle audio stream attached=%d detached=%d, want 0/0", attached, detached)
	}

	var pcm bytes.Buffer
	for range 32 {
		_ = binary.Write(&pcm, binary.LittleEndian, int16(1234))
		_ = binary.Write(&pcm, binary.LittleEndian, int16(-1234))
	}
	runPanelAudio(ctx, "meals", &pcm, func() bool { return false }, 0, nil)
	if attached != 1 || detached != 1 {
		t.Fatalf("attached=%d detached=%d", attached, detached)
	}
}

func TestPanelHolderDetectionMatchesUIDCardAndFBDev(t *testing.T) {
	proc := t.TempDir()
	oldProc := panelProcDir
	t.Cleanup(func() { panelProcDir = oldProc })
	panelProcDir = proc

	makeProc := func(pid int, uid uint32, target, maps string) {
		dir := filepath.Join(proc, fmt.Sprint(pid))
		if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
			t.Fatal(err)
		}
		status := fmt.Sprintf("Name:\tcage\nUid:\t%d\t%d\t%d\t%d\n", uid, uid, uid, uid)
		if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "fd", "3")); err != nil {
			t.Fatal(err)
		}
		if maps != "" {
			if err := os.WriteFile(filepath.Join(dir, "maps"), []byte(maps), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	makeProc(101, 30005, "/dev/dri/card0", "")
	makeProc(102, 30005, "/dev/dri/renderD128", "")
	makeProc(103, 30006, "/dev/dri/card0", "")
	makeProc(104, 30005, "/dev/null", "7f000000-7f400000 rw-s 00000000 00:05 42 /dev/fb0\n")
	makeProc(105, 30005, "/dev/graphics/fb0", "")
	makeProc(106, 30005, "/dev/input/event2", "")

	got := panelHolderPIDs(30005)
	slices.Sort(got)
	want := []int{101, 102, 104, 105, 106}
	if !slices.Equal(got, want) {
		t.Fatalf("panelHolderPIDs(30005) = %v, want %v", got, want)
	}
	if bad := panelHolderPIDs(0); len(bad) != 0 {
		t.Fatalf("panelHolderPIDs(0) = %v, want empty", bad)
	}
	if bad := panelHolderPIDs(1000); len(bad) != 0 {
		t.Fatalf("panelHolderPIDs(1000) = %v, want empty", bad)
	}
}
