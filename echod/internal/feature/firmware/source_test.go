//go:build !panel

package firmware

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/update"
	esphome "github.com/ygelfand/go-esphome-device"
)

// Moving to another update source forgets what the one left offered, and its last error, so the card
// offers nothing from the old source while the new one is checked.
func TestSourceChangedForgetsTheOldOffer(t *testing.T) {
	u := &Firmware{entity: &esphome.Update{}}
	u.found = update.Manifest{Version: "v99.0.0"}
	u.sourceErr = "Can't reach the update source"
	u.SourceChanged()
	if u.found.Version != "" {
		t.Errorf("the old source's offer is still kept: %q", u.found.Version)
	}
	if u.SourceErr() != "" {
		t.Errorf("the old source's error is still kept: %q", u.SourceErr())
	}
	if got := u.state(u.found).LatestVersion; got == "v99.0.0" {
		t.Errorf("the card still offers the old source's %s", got)
	}
}

// A slow check of the source just left says nothing about the one chosen since: neither what it offers
// nor that it is out of reach.
func TestACheckOfASourceLeftIsDropped(t *testing.T) {
	u := Get()
	t.Cleanup(config.UseWithRestore(filepath.Join(t.TempDir(), "state.json")))
	saved := fetchManifest
	t.Cleanup(func() {
		fetchManifest = saved
		u.SourceChanged()
	})
	for name, answer := range map[string]struct {
		m   update.Manifest
		err error
	}{
		"an offer":     {update.Manifest{Version: "v99.0.0"}, nil},
		"out of reach": {update.Manifest{}, fmt.Errorf("%w: test", update.ErrSource)},
	} {
		if err := config.Set().Update().Source("http://198.51.100.7/one/"); err != nil {
			t.Fatal(err)
		}
		u.SourceChanged()
		fetchManifest = func(context.Context, update.Channel) (update.Manifest, error) {
			if err := config.Set().Update().Source("http://198.51.100.7/two/"); err != nil {
				t.Error(err)
			}
			u.SourceChanged()
			return answer.m, answer.err
		}
		if err := u.CheckNow(context.Background()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		u.mu.Lock()
		offered := u.found.Version
		u.mu.Unlock()
		if offered != "" || u.SourceErr() != "" {
			t.Errorf("%s from the source left: offers %q, says %q", name, offered, u.SourceErr())
		}
	}
}

// A manifest past its expiry was fetched all the same: the card no longer says the source can't be reached.
func TestAnExpiredAnswerIsAnAnswerFromTheSource(t *testing.T) {
	u := &Firmware{entity: &esphome.Update{}}
	u.sourceErr = "Can't reach the update source"
	was := fetchManifest
	t.Cleanup(func() { fetchManifest = was })
	fetchManifest = func(context.Context, update.Channel) (update.Manifest, error) {
		return update.Manifest{}, fmt.Errorf("%w: test", update.ErrExpired)
	}
	if err := u.CheckNow(context.Background()); !errors.Is(err, update.ErrExpired) {
		t.Fatalf("the check said %v", err)
	}
	if got := u.SourceErr(); got != "" {
		t.Errorf("still says %q", got)
	}
}
