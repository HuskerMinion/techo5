//go:build linux && !panel

package improv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
	proto "github.com/HuskerMinion/techo5/echod/internal/lib/improv"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wifi"
)

// record keeps what a session set, in order, as a central reading the characteristics would see it.
type record struct{ sets []set }

type set struct {
	uuid  string
	value []byte
}

func (r *record) Set(uuid string, value []byte) {
	r.sets = append(r.sets, set{uuid, append([]byte(nil), value...)})
}

func (r *record) last(uuid string) []byte {
	for i := len(r.sets) - 1; i >= 0; i-- {
		if r.sets[i].uuid == uuid {
			return r.sets[i].value
		}
	}
	return nil
}

func (r *record) all(uuid string) [][]byte {
	var out [][]byte
	for _, s := range r.sets {
		if s.uuid == uuid {
			out = append(out, s.value)
		}
	}
	return out
}

func session(t *testing.T, st proto.State) (*run, *record) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	r := &record{}
	return &run{p: r, state: st, scan: func(context.Context) ([]wifi.Network, error) { return nil, nil }}, r
}

func TestANetworkWaitsForAuthorization(t *testing.T) {
	s, r := session(t, proto.AuthorizationRequired)
	if _, ok := s.command(context.Background(), proto.WiFiFrame(proto.WiFi{SSID: "Home", Passphrase: "password1"})); ok {
		t.Fatal("joined before a button was pressed")
	}
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrNotAuthorized)}) {
		t.Fatalf("error % x", got)
	}
}

func TestANetworkIsJoinedOnceAuthorized(t *testing.T) {
	s, r := session(t, proto.Authorized)
	w, ok := s.command(context.Background(), proto.WiFiFrame(proto.WiFi{SSID: "Home", Passphrase: "password1"}))
	if !ok || w.SSID != "Home" || w.Passphrase != "password1" {
		t.Fatalf("got %+v %v", w, ok)
	}
	if got := r.last(proto.StateUUID); !bytes.Equal(got, []byte{byte(proto.Provisioning)}) {
		t.Fatalf("state % x", got)
	}
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrNone)}) {
		t.Fatalf("error % x", got)
	}

	// A second network while the first is being joined is not started too.
	if _, ok := s.command(context.Background(), proto.WiFiFrame(proto.WiFi{SSID: "Other"})); ok {
		t.Fatal("a second join started while the first ran")
	}

	// A failed join goes back to taking a network.
	s.setError(proto.ErrUnableToConnect)
	s.setState(proto.Authorized)
	if _, ok := s.command(context.Background(), proto.WiFiFrame(proto.WiFi{SSID: "Home", Passphrase: "password2"})); !ok {
		t.Fatal("no second try after a failure")
	}
}

func TestBadFrames(t *testing.T) {
	s, r := session(t, proto.Authorized)
	ctx := context.Background()

	s.command(ctx, []byte{0x01, 0x05, 0x00})
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrInvalidRPC)}) {
		t.Fatalf("malformed: error % x", got)
	}
	s.command(ctx, proto.Frame{Command: proto.CmdWiFiSettings, Data: []byte{0x00, 0x00}}.Bytes())
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrInvalidRPC)}) {
		t.Fatalf("empty ssid: error % x", got)
	}
	s.command(ctx, proto.Frame{Command: 0x7f}.Bytes())
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrUnknownCommand)}) {
		t.Fatalf("unknown: error % x", got)
	}
	if got := r.last(proto.StateUUID); got != nil {
		t.Fatalf("state moved to % x", got)
	}
}

// A scan is answered with one result, as the Improv Bluetooth specification has it, the strongest first.
func TestScanAnswersOneResultStrongestFirst(t *testing.T) {
	s, r := session(t, proto.Authorized)
	s.scan = func(context.Context) ([]wifi.Network, error) {
		return []wifi.Network{{SSID: "Cafe", Signal: -80}, {SSID: "Home", Signal: -48, Secured: true}}, nil
	}
	s.command(context.Background(), proto.Frame{Command: proto.CmdScan}.Bytes())
	got := r.all(proto.RPCResultUUID)
	want := proto.Result(proto.CmdScan, "Home", "-48", "WPA2", "Cafe", "-80", "NO")
	if len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Fatalf("results % x, want % x", got, want)
	}
}

// More networks than a result holds leave out the weakest, and none is cut in half.
func TestScanResultKeepsWholeNetworks(t *testing.T) {
	var nets []wifi.Network
	for i := range 20 {
		nets = append(nets, wifi.Network{SSID: strings.Repeat("n", 20) + strconv.Itoa(i), Signal: -30 - i, Secured: true})
	}
	b := scanResult(nets)
	f, err := proto.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Data) > 255 || len(b) != len(f.Data)+3 {
		t.Fatalf("result of %d bytes", len(b))
	}
	if n := bytes.Count(f.Data, []byte("WPA2")); n == 0 || n == 20 {
		t.Fatalf("%d networks fit, want some but not all", n)
	}
}

func TestAFailedScanStillEnds(t *testing.T) {
	s, r := session(t, proto.Authorized)
	s.scan = func(context.Context) ([]wifi.Network, error) { return nil, errors.New("busy") }
	s.command(context.Background(), proto.Frame{Command: proto.CmdScan}.Bytes())
	if got := r.all(proto.RPCResultUUID); len(got) != 1 || !bytes.Equal(got[0], proto.Result(proto.CmdScan)) {
		t.Fatalf("results %v", got)
	}
}

func TestDeviceInfo(t *testing.T) {
	s, r := session(t, proto.Authorized)
	s.command(context.Background(), proto.Frame{Command: proto.CmdDeviceInfo}.Bytes())
	got := r.last(proto.RPCResultUUID)
	if len(got) < 3 || got[0] != byte(proto.CmdDeviceInfo) {
		t.Fatalf("result % x", got)
	}
	if !bytes.Contains(got, []byte("TECHO5")) {
		t.Fatalf("no firmware name in % x", got)
	}
}

// Before the press only Identify is answered: a scan would list the networks around the device to
// anyone in range, and device info its name.
func TestOnlyIdentifyBeforeAuthorization(t *testing.T) {
	s, r := session(t, proto.AuthorizationRequired)
	scanned := false
	s.scan = func(context.Context) ([]wifi.Network, error) { scanned = true; return nil, nil }
	ctx := context.Background()
	for _, cmd := range []proto.Command{proto.CmdScan, proto.CmdDeviceInfo} {
		s.command(ctx, proto.Frame{Command: cmd}.Bytes())
		if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrNotAuthorized)}) {
			t.Fatalf("command %#x: error % x", cmd, got)
		}
	}
	if scanned || r.all(proto.RPCResultUUID) != nil {
		t.Fatalf("answered before the press: scanned %v, results %v", scanned, r.all(proto.RPCResultUUID))
	}
	s.command(ctx, proto.Frame{Command: proto.CmdIdentify}.Bytes())
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrNone)}) {
		t.Fatalf("identify: error % x", got)
	}
}

// Once a network was joined, another is not taken in the seconds before the session closes.
func TestNoSecondNetworkOnceProvisioned(t *testing.T) {
	s, r := session(t, proto.Provisioned)
	if _, ok := s.command(context.Background(), proto.WiFiFrame(proto.WiFi{SSID: "Other", Passphrase: "password1"})); ok {
		t.Fatal("took a network after one was joined")
	}
	if got := r.last(proto.ErrorUUID); !bytes.Equal(got, []byte{byte(proto.ErrNotAuthorized)}) {
		t.Fatalf("error % x", got)
	}
}

// joins records what joinSent asked to join, and fails every passphrase but ok.
type joins struct {
	ok    string
	asked [][2]string
}

func (j *joins) join(_ context.Context, ssid, pass string) error {
	j.asked = append(j.asked, [2]string{ssid, pass})
	if pass != j.ok {
		return errors.New("wrong passphrase")
	}
	return nil
}

// Spaces at the ends of what was sent, which a phone's keyboard adds, are forgiven: a name only
// found trimmed is taken trimmed, and a passphrase that fails with them is tried once without.
func TestSpacesAtTheEndsAreForgiven(t *testing.T) {
	nets := func(names ...string) func(context.Context) ([]wifi.Network, error) {
		return func(context.Context) ([]wifi.Network, error) {
			var out []wifi.Network
			for _, n := range names {
				out = append(out, wifi.Network{SSID: n})
			}
			return out, nil
		}
	}
	for _, tc := range []struct {
		name    string
		around  []string
		sent    proto.WiFi
		ok      string
		want    [][2]string
		wantErr bool
	}{
		{"a name found only trimmed is taken trimmed", []string{"Home"}, proto.WiFi{SSID: "Home ", Passphrase: "secret12"}, "secret12",
			[][2]string{{"Home", "secret12"}}, false},
		{"a name that is around as sent is kept", []string{"Home ", "Home"}, proto.WiFi{SSID: "Home ", Passphrase: "secret12"}, "secret12",
			[][2]string{{"Home ", "secret12"}}, false},
		{"a passphrase that fails with spaces is tried once trimmed", []string{"Home"}, proto.WiFi{SSID: "Home", Passphrase: "secret12 "}, "secret12",
			[][2]string{{"Home", "secret12 "}, {"Home", "secret12"}}, false},
		{"a passphrase with no spaces at its ends is tried once", []string{"Home"}, proto.WiFi{SSID: "Home", Passphrase: "wrongone"}, "secret12",
			[][2]string{{"Home", "wrongone"}}, true},
		{"trimmed and still wrong fails", []string{"Home"}, proto.WiFi{SSID: "Home", Passphrase: " wrongone "}, "secret12",
			[][2]string{{"Home", " wrongone "}, {"Home", "wrongone"}}, true},
	} {
		j := &joins{ok: tc.ok}
		s := &run{scan: nets(tc.around...), join: j.join}
		err := s.joinSent(context.Background(), tc.sent)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err %v", tc.name, err)
		}
		if fmt.Sprint(j.asked) != fmt.Sprint(tc.want) {
			t.Errorf("%s: joined %q, want %q", tc.name, j.asked, tc.want)
		}
	}
}

// fakePeripheral records pairing and lifecycle calls made by Improv.session.
type fakePeripheral struct {
	mu          sync.Mutex
	advertising bool
	enableErr   error
	enabled     int
	disabled    int
	closed      int
	pairingOn   bool
	onEnable    func()
	onDisable   func()
	writeCmd    func([]byte)
	rec         record
}

func (f *fakePeripheral) Set(uuid string, value []byte) {
	f.mu.Lock()
	f.rec.Set(uuid, value)
	f.mu.Unlock()
}

func (f *fakePeripheral) Advertising() bool { return f.advertising }

func (f *fakePeripheral) EnablePairing() error {
	f.mu.Lock()
	f.enabled++
	err := f.enableErr
	if err == nil {
		f.pairingOn = true
	}
	cb := f.onEnable
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if cb != nil {
		cb()
	}
	return nil
}

func (f *fakePeripheral) DisablePairing() {
	f.mu.Lock()
	var cb func()
	if f.pairingOn {
		f.pairingOn = false
		f.disabled++
		cb = f.onDisable
	}
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (f *fakePeripheral) Close() error {
	f.DisablePairing()
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
	return nil
}

func newTestImprov() *Improv {
	return &Improv{
		asks:    make(chan why, 1),
		pressed: make(chan struct{}, 1),
		stop:    make(chan struct{}, 1),
	}
}

func stubSessionHooks(t *testing.T, fp *fakePeripheral) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	origOpen := openPeripheral
	origOffer := offerAdvert
	origHold := holdProxy
	origSetting := markSettingUp
	origSpeak := settingUp
	origIdle := improvIdle
	origMost := improvMost
	origDone := improvDoneHold
	origScan := improvScan
	origJoin := improvJoin
	origURL := improvSetupURL
	origOpenSetup := openSetup
	t.Cleanup(func() {
		openPeripheral = origOpen
		offerAdvert = origOffer
		holdProxy = origHold
		markSettingUp = origSetting
		settingUp = origSpeak
		improvIdle = origIdle
		improvMost = origMost
		improvDoneHold = origDone
		improvScan = origScan
		improvJoin = origJoin
		improvSetupURL = origURL
		openSetup = origOpenSetup
	})

	openPeripheral = func(_ dbus.ObjectPath, _ string, cs []bluez.CharSpec, _ bluez.AdvertSpec) (peripheral, error) {
		for _, c := range cs {
			if c.UUID == proto.RPCCommandUUID {
				fp.mu.Lock()
				fp.writeCmd = c.Write
				fp.mu.Unlock()
			}
		}
		return fp, nil
	}
	offerAdvert = func(_, _ []byte) (func(), error) { return func() {}, nil }
	holdProxy = func() func() { return func() {} }
	markSettingUp = func(bool) {}
	settingUp = func() bool { return false }
	improvIdle = 2 * time.Second
	improvMost = 5 * time.Second
	improvDoneHold = 15 * time.Millisecond
	improvScan = func(context.Context) ([]wifi.Network, error) { return nil, nil }
	improvJoin = func(context.Context, string, string) error { return nil }
	improvSetupURL = func(context.Context) string { return "http://198.51.100.10:8080/" }
	setupOpened.Store(0)
	openSetup = func() { setupOpened.Add(1) }
}

// setupOpened counts the setup page put up for the address a join hands back.
var setupOpened atomic.Int32

func TestSessionEnablesAndDisablesPairing(t *testing.T) {
	t.Run("joined", func(t *testing.T) {
		fp := &fakePeripheral{advertising: true}
		stubSessionHooks(t, fp)
		fp.onEnable = func() {
			go func() {
				fp.mu.Lock()
				w := fp.writeCmd
				fp.mu.Unlock()
				w(proto.WiFiFrame(proto.WiFi{SSID: "Office", Passphrase: "password1"}))
			}()
		}
		m := newTestImprov()
		if !m.session(context.Background(), asked) {
			t.Fatal("session returned false")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 1 || fp.disabled != 1 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d disabled=%d closed=%d pairingOn=%v", fp.enabled, fp.disabled, fp.closed, fp.pairingOn)
		}
		if got := fp.rec.last(proto.StateUUID); !bytes.Equal(got, []byte{byte(proto.Provisioned)}) {
			t.Fatalf("state % x, want Provisioned", got)
		}
		// The address handed back is the setup page's, so the page was put up for it.
		if n := setupOpened.Load(); n != 1 {
			t.Fatalf("setup page opened %d times on a join, want 1", n)
		}
	})

	t.Run("idle timeout", func(t *testing.T) {
		fp := &fakePeripheral{advertising: true}
		stubSessionHooks(t, fp)
		improvIdle = 20 * time.Millisecond
		m := newTestImprov()
		if !m.session(context.Background(), asked) {
			t.Fatal("session returned false")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 1 || fp.disabled != 1 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d disabled=%d closed=%d pairingOn=%v", fp.enabled, fp.disabled, fp.closed, fp.pairingOn)
		}
	})

	t.Run("context canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fp := &fakePeripheral{advertising: true, onEnable: cancel}
		stubSessionHooks(t, fp)
		m := newTestImprov()
		if !m.session(ctx, asked) {
			t.Fatal("session returned false")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 1 || fp.disabled != 1 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d disabled=%d closed=%d pairingOn=%v", fp.enabled, fp.disabled, fp.closed, fp.pairingOn)
		}
	})

	t.Run("mute button stop", func(t *testing.T) {
		m := newTestImprov()
		fp := &fakePeripheral{advertising: true}
		fp.onEnable = func() {
			m.stop <- struct{}{}
		}
		stubSessionHooks(t, fp)
		if !m.session(context.Background(), asked) {
			t.Fatal("session returned false")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 1 || fp.disabled != 1 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d disabled=%d closed=%d pairingOn=%v", fp.enabled, fp.disabled, fp.closed, fp.pairingOn)
		}
	})

	t.Run("advertising failure never enables pairing", func(t *testing.T) {
		fp := &fakePeripheral{advertising: false}
		stubSessionHooks(t, fp)
		offerAdvert = func(_, _ []byte) (func(), error) { return nil, errors.New("hci busy") }
		m := newTestImprov()
		if m.session(context.Background(), asked) {
			t.Fatal("session succeeded despite advertising failure")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 0 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d closed=%d pairingOn=%v", fp.enabled, fp.closed, fp.pairingOn)
		}
	})

	t.Run("disables pairing before doneHold", func(t *testing.T) {
		fp := &fakePeripheral{advertising: true}
		stubSessionHooks(t, fp)
		improvDoneHold = 150 * time.Millisecond
		disabledCh := make(chan struct{}, 1)
		fp.onDisable = func() {
			select {
			case disabledCh <- struct{}{}:
			default:
			}
		}
		fp.onEnable = func() {
			go func() {
				fp.mu.Lock()
				w := fp.writeCmd
				fp.mu.Unlock()
				w(proto.WiFiFrame(proto.WiFi{SSID: "Office", Passphrase: "password1"}))
			}()
		}
		m := newTestImprov()
		done := make(chan bool, 1)
		go func() {
			done <- m.session(context.Background(), asked)
		}()
		select {
		case <-disabledCh:
		case <-time.After(time.Second):
			t.Fatal("DisablePairing not called on Provisioned")
		}
		select {
		case <-done:
			t.Fatal("session returned before doneHold elapsed")
		default:
		}
		select {
		case ok := <-done:
			if !ok {
				t.Fatal("session returned false")
			}
		case <-time.After(time.Second):
			t.Fatal("session did not return after doneHold")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 1 || fp.disabled != 1 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d disabled=%d closed=%d pairingOn=%v", fp.enabled, fp.disabled, fp.closed, fp.pairingOn)
		}
	})

	t.Run("EnablePairing failure still offers setup, unpaired", func(t *testing.T) {
		fp := &fakePeripheral{advertising: true, enableErr: errors.New("agent failed")}
		stubSessionHooks(t, fp)
		m := newTestImprov()
		if !m.session(context.Background(), offline) {
			t.Fatal("session gave up on the window when only pairing failed")
		}
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if fp.enabled != 1 || fp.closed != 1 || fp.pairingOn {
			t.Fatalf("enabled=%d closed=%d pairingOn=%v", fp.enabled, fp.closed, fp.pairingOn)
		}
	})
}

func TestClearStalePairableOnStartup(t *testing.T) {
	origClear := clearPairable
	origRetry := clearPairableRetry
	origTimeout := clearPairableTimeout
	origLimit := clearPairableLimit
	t.Cleanup(func() {
		clearPairable = origClear
		clearPairableRetry = origRetry
		clearPairableTimeout = origTimeout
		clearPairableLimit = origLimit
	})
	clearPairableRetry = 5 * time.Millisecond
	clearPairableTimeout = time.Second
	clearPairableLimit = time.Second

	// Retries until bluetoothd responds, then stops.
	var calls atomic.Int32
	var once1 sync.Once
	done := make(chan struct{})
	clearPairable = func(context.Context) error {
		if calls.Add(1) < 3 {
			return errors.New("bluetoothd not up yet")
		}
		once1.Do(func() { close(done) })
		return nil
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	m := newTestImprov()
	m.clearStalePairable(ctx1)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("clearStalePairable did not succeed after retries")
	}
	cancel1()
	if got := calls.Load(); got != 3 {
		t.Fatalf("calls = %d, want 3", got)
	}

	// Skips clearing while an Improv session is open, then clears once it closes.
	var openCalls atomic.Int32
	var once2 sync.Once
	done2 := make(chan struct{})
	clearPairable = func(context.Context) error {
		openCalls.Add(1)
		once2.Do(func() { close(done2) })
		return nil
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	m2 := newTestImprov()
	m2.mu.Lock()
	m2.open = true
	m2.mu.Unlock()
	m2.clearStalePairable(ctx2)
	time.Sleep(20 * time.Millisecond)
	if got := openCalls.Load(); got != 0 {
		t.Fatalf("clearPairable ran %d times while session open", got)
	}
	m2.mu.Lock()
	m2.open = false
	m2.mu.Unlock()
	select {
	case <-done2:
	case <-time.After(time.Second):
		t.Fatal("clearStalePairable did not clear once session closed")
	}
	cancel2()

	// Retries when ClearPairable reports an active pairing holder (ErrPairingActive) instead of
	// treating the deferred cleanup as done.
	var activeCalls atomic.Int32
	var once3 sync.Once
	done3 := make(chan struct{})
	clearPairable = func(context.Context) error {
		if activeCalls.Add(1) < 3 {
			return bluez.ErrPairingActive
		}
		once3.Do(func() { close(done3) })
		return nil
	}
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	m3 := newTestImprov()
	m3.clearStalePairable(ctx3)
	select {
	case <-done3:
	case <-time.After(time.Second):
		t.Fatal("clearStalePairable did not retry after ErrPairingActive")
	}
	cancel3()
	if got := activeCalls.Load(); got != 3 {
		t.Fatalf("activeCalls = %d, want 3", got)
	}
}

// Only an offer made by itself waits for a press, and only for the action button's: one asked for with the
// mute button has let the phone in already.
func TestAwaitsAPressOnlyWhenItLetsThePhoneIn(t *testing.T) {
	tap := buttons.Event{Name: buttons.Action, Kind: buttons.Tap}
	for _, c := range []struct {
		open, byPress bool
		e             buttons.Event
		want          bool
	}{
		{false, false, tap, false},
		{true, true, tap, true},
		{true, true, buttons.Event{Name: buttons.Action, Kind: buttons.DoubleTap}, true},
		{true, true, buttons.Event{Name: buttons.VolumeUp, Kind: buttons.Tap}, false},
		{true, false, tap, false},
		{false, true, tap, false},
	} {
		if got := (&Improv{open: c.open, byPress: c.byPress}).awaits(c.e); got != c.want {
			t.Errorf("open %v, by a press %v, %v: %v, want %v", c.open, c.byPress, c.e, got, c.want)
		}
	}
}
