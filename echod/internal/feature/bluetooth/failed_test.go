package bluetooth

import (
	"bytes"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
)

// failRadio is a scanner that does not start while fail is set.
type failRadio struct {
	holdRadio
	fail error
}

func (r *failRadio) Start(scan, active bool, advertisement []byte, found func(ble.Advertisement)) error {
	if r.fail != nil {
		return r.fail
	}
	return r.holdRadio.Start(scan, active, advertisement, found)
}

// A radio that never starts is tried again and again, and says why once: again only for another reason, or
// when it had started in between.
func TestARadioThatNeverStartsSaysSoOnce(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Bluetooth().Proxy(true); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })

	down, busy := errors.New("network is down"), errors.New("busy")
	radio := &failRadio{}
	b := &Proxy{proxy: &esphome.BluetoothProxy{}, radio: radio, wanted: make(chan struct{}, 1)}
	said := 0
	for i, step := range []struct {
		fail error
		says bool
	}{{down, true}, {down, false}, {down, false}, {busy, true}, {busy, false}, {down, true}, {nil, false}, {down, true}, {down, false}} {
		radio.fail = step.fail
		radio.Stop()
		if b.tune(beaconState{minor: -1}) != (step.fail == nil) {
			t.Fatalf("step %d: the wrong answer for %v", i, step.fail)
		}
		if step.says {
			said++
		}
		if n := strings.Count(log.String(), "failed to start"); n != said {
			t.Fatalf("step %d: said %d times, want %d", i, n, said)
		}
	}
}
