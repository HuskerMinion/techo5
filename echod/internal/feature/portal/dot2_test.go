package portal

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// newDot2Portal is a test portal with the Echo Dot 2nd gen's access point: wpa_supplicant on p2p0, which
// is not there until wmtWifi is told S.
func newDot2Portal() *testPortal {
	tp := newTestPortal()
	tp.ap = apWay{iface: p2pAP, supplicant: true}
	tp.f.files[wmtWifi] = nil
	return tp
}

// The Dot 2's hotspot: wmtWifi told S once for p2p0, wpa_supplicant from a file of root's alone with the
// password in it and none on its command line, the same fence on p2p0 and no ap0 anywhere, and a teardown
// that leaves p2p0 up and registered; a second hotspot tells wmtWifi nothing again.
func TestDot2Hotspot(t *testing.T) {
	tp := newDot2Portal()
	tp.detected(t)
	if !tp.State().Capable {
		t.Fatal("not offered with wmtWifi there")
	}
	tp.StartFromScreen()
	tp.after(0)
	h := tp.State().Hotspot
	if h.Phase != Running {
		t.Fatalf("hotspot %+v", h)
	}
	if !slices.Equal(tp.f.wmt, []string{"S\n"}) {
		t.Errorf("wmtWifi was told %q", tp.f.wmt)
	}
	conf := string(tp.f.files[apSupConf])
	if tp.f.modes[apSupConf] != 0o600 || tp.f.modes[apSupCtrl] != 0o700 {
		t.Errorf("modes: config %o, control folder %o", tp.f.modes[apSupConf], tp.f.modes[apSupCtrl])
	}
	for _, want := range []string{"ctrl_interface=" + apSupCtrl, "ap_scan=2", "ap_isolate=1", `ssid="` + h.Name + `"`, "mode=2",
		"frequency=2437", "key_mgmt=WPA-PSK", "proto=RSN", "pairwise=CCMP", "group=CCMP", `psk="` + h.Password + `"`} {
		if !strings.Contains(conf, want) {
			t.Errorf("the config has no %q:\n%s", want, conf)
		}
	}
	var started []string
	for _, c := range tp.f.commands() {
		if strings.Contains(c, h.Password) {
			t.Errorf("the password is on a command line: %s", c)
		}
		if strings.Contains(c, "ap0") {
			t.Errorf("ap0 on a Dot 2: %s", c)
		}
		if strings.HasPrefix(c, "start ") {
			started = append(started, strings.Fields(c)[1])
		}
	}
	if !slices.Equal(started, []string{"wpa_supplicant", "dnsmasq"}) {
		t.Errorf("started %v", started)
	}
	for _, want := range []string{
		"start wpa_supplicant -i p2p0 -D nl80211 -c " + apSupConf + " -P " + apSupPid,
		ipt + " -w -I INPUT 1 -i p2p0 -j " + chainIn,
		ipt + " -w -A " + chainFwd + " -i p2p0 -o wlan0 -s 10.213.47.0/24 -j ACCEPT",
		"ip addr add 10.213.47.1/24 dev p2p0",
	} {
		if !slices.Contains(tp.f.commands(), want) {
			t.Errorf("no %q", want)
		}
	}
	tp.Cancel()
	tp.after(0)
	if slices.Contains(tp.f.commands(), "ip link set p2p0 down") {
		t.Error("p2p0 was put down: its driver is left as it made it")
	}
	if !slices.Contains(tp.f.commands(), "ip addr flush dev p2p0") {
		t.Error("the address stayed on p2p0")
	}
	if _, ok := tp.f.files[apSupConf]; ok {
		t.Error("the config with the password stayed")
	}
	leftOn(t, tp.f, p2pAP)
	tp.after(2 * shownFor)
	tp.StartFromScreen()
	tp.after(0)
	if tp.State().Hotspot.Phase != Running || len(tp.f.wmt) != 1 {
		t.Errorf("a second hotspot: %v, wmtWifi told %q", tp.State().Hotspot.Phase, tp.f.wmt)
	}
}

// A driver that takes S and makes no p2p0, and a wpa_supplicant whose access point does not come up, end
// the hotspot for the boot; what wpa_supplicant said is kept for the log, but never a line with a key.
func TestDot2HotspotFails(t *testing.T) {
	savedP2P, savedReady := p2pWithin, readyWithin
	p2pWithin, readyWithin = 50*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { p2pWithin, readyWithin = savedP2P, savedReady })

	tp := newDot2Portal()
	tp.f.noP2P = true
	tp.detected(t)
	tp.StartFromScreen()
	tp.after(0)
	if st := tp.State(); st.Hotspot.Phase != Failed || st.Capable {
		t.Errorf("no p2p0: %+v", st)
	}

	tp = newDot2Portal()
	tp.f.silent = true
	tp.detected(t)
	tp.StartFromScreen()
	tp.after(0)
	if st := tp.State(); st.Hotspot.Phase != Failed {
		t.Errorf("no AP-ENABLED: %+v", st)
	}
	leftOn(t, tp.f, p2pAP)

	s := &session{pl: plan{password: "1234567890123456"}}
	s.hostapdLine("p2p0: WPA: psk=00112233")
	s.hostapdLine("p2p0: passphrase 1234567890123456")
	s.hostapdLine("Failed to set TX queue parameters for queue 0.")
	if got := s.hostapdSaid(); got != "Failed to set TX queue parameters for queue 0." {
		t.Errorf("kept %q", got)
	}
}
