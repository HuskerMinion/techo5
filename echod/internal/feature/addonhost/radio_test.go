package addonhost

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type fakeRadioBackend struct {
	mu          sync.Mutex
	hr          home.Radio
	isFollowing bool
	isCarried   bool
	isLive      bool
	ownPlaying  bool
	ownPaused   bool
	isClaiming  bool
	played      []string
	stopped     int
	onChange    func()
}

func (f *fakeRadioBackend) radio() home.Radio {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hr
}

func (f *fakeRadioBackend) play(station string) {
	f.mu.Lock()
	f.played = append(f.played, station)
	f.hr.Chosen = station
	f.isClaiming = true
	fn := f.onChange
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (f *fakeRadioBackend) stop() {
	f.mu.Lock()
	f.stopped++
	f.isLive = false
	f.ownPlaying = false
	f.isClaiming = false
	f.hr.Now, f.hr.Chosen, f.hr.Title, f.hr.Artist = "", "", "", ""
	fn := f.onChange
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (f *fakeRadioBackend) following() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.isFollowing }
func (f *fakeRadioBackend) carried() bool   { f.mu.Lock(); defer f.mu.Unlock(); return f.isCarried }
func (f *fakeRadioBackend) live() bool      { f.mu.Lock(); defer f.mu.Unlock(); return f.isLive }
func (f *fakeRadioBackend) playing() (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ownPlaying, f.ownPaused
}
func (f *fakeRadioBackend) claiming() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.isClaiming }
func (f *fakeRadioBackend) listen(onChange func()) {
	f.mu.Lock()
	f.onChange = onChange
	f.mu.Unlock()
}

// deviceRadio maps home.Radio sources to radio1's vocabulary, refuses unlisted station names with
// not_found, reports and stops only the built-in radio (never followed rooms, carried streams or
// non-live audio), and Host.HasRadioControl reflects the open grant.
func TestDeviceRadioAndHostGrant(t *testing.T) {
	fb := &fakeRadioBackend{
		hr: home.Radio{
			Source:   config.RadioFavorites,
			Stations: []string{"KEXP 90.3", "BBC Radio 6 Music"},
		},
	}
	dr := &deviceRadio{b: fb}

	// Source mapping across all four home radio sources.
	for _, tc := range []struct {
		homeSource string
		wantSource string
	}{
		{config.RadioFavorites, addonapi.RadioSourceFavorite},
		{config.RadioOwn, addonapi.RadioSourceSaved},
		{config.RadioLocal, addonapi.RadioSourceNearby},
		{config.RadioPopular, addonapi.RadioSourceNearby},
	} {
		fb.mu.Lock()
		fb.hr.Source = tc.homeSource
		fb.mu.Unlock()
		got := dr.RadioList()
		if len(got) != 2 || got[0].Name != "KEXP 90.3" || got[0].Source != tc.wantSource {
			t.Errorf("source %q -> %+v, want %q", tc.homeSource, got, tc.wantSource)
		}
	}

	// Play refuses names not on the list and delegates listed ones.
	if err := dr.RadioPlay("Not Listed"); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Fatalf("RadioPlay(unlisted): %v, want not_found", err)
	}
	if err := dr.RadioPlay("KEXP 90.3"); err != nil {
		t.Fatalf("RadioPlay(listed): %v", err)
	}
	// Claiming (station asked, stream not yet live): active so status names Chosen and stop works,
	// and never leaks another source's overlaid Now/Title/Artist metadata.
	fb.mu.Lock()
	fb.hr.Now = "Bluetooth Phone"
	fb.hr.Title = "Private Podcast"
	fb.hr.Artist = "Other Source"
	fb.mu.Unlock()
	wantClaim := addonapi.RadioState{Station: "KEXP 90.3"}
	if st := dr.RadioStatus(); st != wantClaim {
		t.Fatalf("status while claiming = %+v, want %+v (must not leak overlaid metadata)", st, wantClaim)
	}

	// Live built-in radio playing: full metadata reported.
	fb.mu.Lock()
	fb.isClaiming = false
	fb.isLive = true
	fb.ownPlaying = true
	fb.hr.Now = "KEXP 90.3"
	fb.hr.Title = "Take It Easy"
	fb.hr.Artist = "Eagles"
	fb.mu.Unlock()
	want := addonapi.RadioState{Playing: true, Station: "KEXP 90.3", Title: "Take It Easy", Artist: "Eagles", Live: true}
	if st := dr.RadioStatus(); st != want {
		t.Fatalf("live status = %+v, want %+v", st, want)
	}

	// Followed room, carried stream, or non-live audio: hidden from status and refused by stop.
	for name, set := range map[string]func(){
		"following": func() { fb.isFollowing, fb.isCarried, fb.isLive = true, false, true },
		"carried":   func() { fb.isFollowing, fb.isCarried, fb.isLive = false, true, true },
		"non-live":  func() { fb.isFollowing, fb.isCarried, fb.isLive = false, false, false },
	} {
		fb.mu.Lock()
		set()
		fb.mu.Unlock()
		if st := dr.RadioStatus(); st != (addonapi.RadioState{}) {
			t.Errorf("%s: RadioStatus = %+v, want zero", name, st)
		}
		if err := dr.RadioStop(); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: RadioStop = %v, want bad_request", name, err)
		}
	}

	// Back to live built-in radio -> stop succeeds.
	fb.mu.Lock()
	fb.isFollowing, fb.isCarried, fb.isLive, fb.ownPlaying = false, false, true, true
	fb.mu.Unlock()
	if err := dr.RadioStop(); err != nil {
		t.Fatalf("RadioStop while live: %v", err)
	}

	// End-to-end through Host.startRadioWith + HasRadioControl.
	r := newHostRig(t)
	r.h.startRadioWith(fb)
	if r.h.HasRadioControl("meals") {
		t.Fatal("HasRadioControl true before Open")
	}
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, addonapi.CapRadioControl)
	r.g.Agreed.Capabilities = append(r.g.Agreed.Capabilities, addonapi.CapRadioControl)
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	if !r.h.HasRadioControl("meals") {
		t.Fatal("HasRadioControl false after Open with radio.control")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	list, err := c.RadioList(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("RadioList via host = %+v, err = %v", list, err)
	}
}
