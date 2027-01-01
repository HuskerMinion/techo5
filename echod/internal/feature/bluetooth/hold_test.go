package bluetooth

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/ble"
)

// holdRadio is a scanner that remembers how it was started.
type holdRadio struct {
	running, scanning bool
	advertisement     []byte
	starts            int
}

func (r *holdRadio) Start(scan, _ bool, advertisement []byte, _ func(ble.Advertisement)) error {
	r.running, r.scanning, r.advertisement = true, scan, advertisement
	r.starts++
	return nil
}
func (r *holdRadio) Stop()           { r.running, r.scanning, r.advertisement = false, false, nil }
func (r *holdRadio) Running() bool   { return r.running }
func (r *holdRadio) Scanning() bool  { return r.scanning }
func (r *holdRadio) Reports() uint64 { return 0 }

// A hold takes the radio off, scanning and beacon both; holds nest, a release given twice counts once,
// and the last release brings the proxy back as it was.
func TestAHoldTakesTheRadioOffUntilReleased(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Bluetooth().Proxy(true); err != nil {
		t.Fatal(err)
	}
	was := holdWait
	holdWait = 0
	t.Cleanup(func() { holdWait = was })
	radio := &holdRadio{}
	beacon := beaconState{advertisement: []byte{0x02, 0x01, 0x06}, minor: 7}
	b := &Proxy{proxy: &esphome.BluetoothProxy{}, radio: radio, wanted: make(chan struct{}, 1)}

	b.tune(beacon)
	if !radio.running || !radio.scanning || radio.advertisement == nil {
		t.Fatalf("not started as wanted: %+v", radio)
	}

	first := b.Hold() // the radio stops only when tune runs: there is no settle goroutine here
	b.tune(beacon)
	if radio.running {
		t.Fatalf("still running while held: %+v", radio)
	}
	second := b.Hold()
	first()
	first()
	b.tune(beacon)
	if radio.running {
		t.Fatal("running again with a hold still out")
	}
	second()
	b.tune(beacon)
	if !radio.running || !radio.scanning || radio.advertisement == nil {
		t.Fatalf("not back as it was: %+v", radio)
	}
	if radio.starts != 2 {
		t.Fatalf("started %d times", radio.starts)
	}
}

// offerRadio is a holdRadio that can also be lent out to advertise a service.
type offerRadio struct {
	holdRadio
	offered []byte
	fail    error
}

func (r *offerRadio) Offer(advertisement, _ []byte) error {
	if r.fail != nil {
		return r.fail
	}
	r.running, r.offered = true, advertisement
	return nil
}

// The held radio, lent out, is left advertising by tune until it is given back; then the release
// brings the proxy back as before.
func TestAHeldRadioIsLentUntilGivenBack(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Bluetooth().Proxy(true); err != nil {
		t.Fatal(err)
	}
	was := holdWait
	holdWait = 0
	t.Cleanup(func() { holdWait = was })
	radio := &offerRadio{}
	beacon := beaconState{advertisement: []byte{0x02, 0x01, 0x06}, minor: 7}
	b := &Proxy{proxy: &esphome.BluetoothProxy{}, radio: radio, wanted: make(chan struct{}, 1)}
	b.tune(beacon)

	if _, err := b.Offer([]byte{1}, nil); err == nil {
		t.Fatal("lent without a hold")
	}
	release := b.Hold()
	b.tune(beacon)
	done, err := b.Offer([]byte{1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Offering() {
		t.Fatal("not reported as offering while lent")
	}
	if _, err := b.Offer([]byte{2}, nil); err == nil {
		t.Fatal("lent twice")
	}
	b.tune(beacon)
	if !radio.running || radio.offered == nil || radio.scanning {
		t.Fatalf("not advertising the service while lent: %+v", radio)
	}

	// A second hold while lent must return promptly without waiting out holdWait, and keep the radio held
	// until both holds are released (#836).
	holdWait = time.Second
	t0 := time.Now()
	second := b.Hold()
	if elapsed := time.Since(t0); elapsed >= 500*time.Millisecond {
		t.Fatalf("Hold() waited %v while radio was lent", elapsed)
	}
	holdWait = 0

	done()
	done()
	if b.Offering() {
		t.Fatal("still reported as offering once given back")
	}
	if radio.running {
		t.Fatal("still running once given back")
	}
	release()
	b.tune(beacon)
	if radio.running {
		t.Fatalf("started before second hold was released: %+v", radio)
	}
	second()
	b.tune(beacon)
	if !radio.running || !radio.scanning || radio.advertisement == nil {
		t.Fatalf("not back as it was: %+v", radio)
	}
}

// A radio with no Offer, such as the Shows' BlueZ scanner, says so.
func TestARadioWithoutOfferSaysSo(t *testing.T) {
	b := &Proxy{proxy: &esphome.BluetoothProxy{}, radio: &holdRadio{}, wanted: make(chan struct{}, 1)}
	b.held = 1
	if _, err := b.Offer([]byte{1}, nil); !errors.Is(err, ErrCannotOffer) {
		t.Fatalf("got %v", err)
	}
}

// Only a kernel with no stack on hci0 is ErrCannotOffer, for Improv to stop trying; a one-off failure
// is not, and leaves the radio free to be lent again.
func TestOnlyAMissingKernelStackIsForGood(t *testing.T) {
	radio := &offerRadio{fail: ble.ErrNoKernelStack}
	b := &Proxy{proxy: &esphome.BluetoothProxy{}, radio: radio, wanted: make(chan struct{}, 1)}
	b.held = 1
	if _, err := b.Offer([]byte{1}, nil); !errors.Is(err, ErrCannotOffer) {
		t.Fatalf("no kernel stack: got %v", err)
	}
	radio.fail = errors.New("ble: the radio is in use")
	if _, err := b.Offer([]byte{1}, nil); err == nil || errors.Is(err, ErrCannotOffer) {
		t.Fatalf("one-off: got %v", err)
	}
	radio.fail = nil
	if _, err := b.Offer([]byte{1}, nil); err != nil {
		t.Fatalf("not lent again after a failure: %v", err)
	}
}

// The proxy's switch counts while something on the device keeps the radio scanning: its beacon comes and
// goes with it, and Home Assistant hears nothing with it off.
func TestTheSwitchCountsWhileAWatcherScans(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	set := func(on bool) {
		t.Helper()
		if err := config.Set().Bluetooth().Proxy(on); err != nil {
			t.Fatal(err)
		}
	}
	set(false)
	radio := &holdRadio{}
	beacon := beaconState{advertisement: []byte{0x02, 0x01, 0x06}, minor: 7}
	b := &Proxy{proxy: &esphome.BluetoothProxy{}, radio: radio, wanted: make(chan struct{}, 1), reports: make(chan ble.Advertisement, 4)}
	heard := 0
	stop := b.Watch(func(ble.Advertisement) { heard++ })
	defer stop()

	b.tune(beacon)
	if !radio.scanning || radio.advertisement != nil {
		t.Fatalf("off, with a watcher: %+v", radio)
	}
	b.found(ble.Advertisement{})
	if heard != 1 || len(b.reports) != 0 {
		t.Errorf("off: the watcher heard %d, %d were for Home Assistant", heard, len(b.reports))
	}

	set(true)
	b.tune(beacon)
	if !radio.scanning || radio.advertisement == nil {
		t.Errorf("switched on, no beacon: %+v", radio)
	}
	starts := radio.starts
	b.tune(beacon)
	if radio.starts != starts {
		t.Error("started again with nothing changed")
	}

	set(false)
	b.tune(beacon)
	if !radio.scanning || radio.advertisement != nil {
		t.Errorf("switched off, the beacon goes on: %+v", radio)
	}
}

// Watchers come and go while the radio's reader tells them (for the race detector).
func TestWatchersComeAndGoWhileTheRadioTells(t *testing.T) {
	b := &Proxy{wanted: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 500 {
			tell(ble.Advertisement{})
		}
	}()
	for range 500 {
		a, c := b.Watch(func(ble.Advertisement) {}), b.Watch(func(ble.Advertisement) {})
		a()
		c()
	}
	<-done
}
