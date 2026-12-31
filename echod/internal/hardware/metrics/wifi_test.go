package metrics

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/nl80211"
)

const procDev = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:   57601     175    0    0    0     0          0         0    57601     175    0    0    0     0       0          0
 wlan0: 978791061 1893604    0    0    0     0          0         0 166584691  603732    0    8    0     0       0          0
`

// wifiRoot writes the proc files a board has, and leaves out any that are given as "".
func wifiRoot(t *testing.T, wireless string) Reader {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{"proc/net/dev": procDev}
	if wireless != "" {
		files["proc/net/wireless"] = wireless
	}
	for path, body := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Reader{Root: root}
}

// fakeLink stands in for nl80211 for one test, and counts how often it was asked.
func fakeLink(t *testing.T, dbm int, err error) *int {
	t.Helper()
	calls := 0
	was := linkSignal
	linkSignal = func(iface string) (int, error) {
		calls++
		if iface != "wlan0" {
			t.Errorf("nl80211 asked about %q, want wlan0", iface)
		}
		return dbm, err
	}
	t.Cleanup(func() { linkSignal = was })
	return &calls
}

// fakeWpa stands in for wpa_cli for one test, and counts how often it was asked.
func fakeWpa(t *testing.T, out string, err error) *int {
	t.Helper()
	calls := 0
	was := wpaSignal
	wpaSignal = func(iface string) ([]byte, error) {
		calls++
		if iface != "wlan0" {
			t.Errorf("wpa_cli asked about %q, want wlan0", iface)
		}
		return []byte(out), err
	}
	t.Cleanup(func() { wpaSignal = was })
	return &calls
}

const procWireless = "Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE\n" +
	" face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22\n" +
	" wlan0: 0000   58.  -52.  -256        0      0      0      0      0        0\n"

// nl80211's answer is the signal, whatever the file says, and nothing else is asked. The bytes still
// come from /proc/net/dev.
func TestWifiSignalFromNl80211(t *testing.T) {
	calls := fakeLink(t, -35, nil)
	wpa := fakeWpa(t, "RSSI=-1\n", nil)
	signal, rx, tx := wifiRoot(t, procWireless).Wifi()
	if !signal.Known || signal.Value != -35 {
		t.Errorf("signal = %+v, want -35", signal)
	}
	if *calls != 1 || *wpa != 0 {
		t.Errorf("nl80211 asked %d times and wpa_cli %d, want once and never", *calls, *wpa)
	}
	if rx.Value != 978791061 || tx.Value != 166584691 {
		t.Errorf("rx, tx = %v, %v", rx.Value, tx.Value)
	}
}

// Where nl80211 cannot tell, the file is read as before and the supplicant is not asked.
func TestWifiSignalFromProcWirelessWhereNl80211CannotTell(t *testing.T) {
	for name, err := range map[string]error{
		"not cfg80211's": nl80211.ErrNotWireless,
		"no signal":      fmt.Errorf("asking: %w", nl80211.ErrNoSignal),
		"refused":        fmt.Errorf("asking: %w", syscall.EPERM),
		"not understood": fmt.Errorf("asking: %w", syscall.EINVAL),
		"a stale scan":   nl80211.ErrNotJoined,
	} {
		t.Run(name, func(t *testing.T) {
			fakeLink(t, 0, err)
			wpa := fakeWpa(t, "RSSI=-1\n", nil)
			if signal, _, _ := wifiRoot(t, procWireless).Wifi(); !signal.Known || signal.Value != -52 || *wpa != 0 {
				t.Errorf("signal = %+v after %d wpa_cli runs, want -52 and none", signal, *wpa)
			}
		})
	}
}

// The file may keep the level as an unsigned byte.
func TestWifiSignalFromProcWirelessAsAnUnsignedByte(t *testing.T) {
	fakeLink(t, 0, nl80211.ErrNotWireless)
	if signal, _, _ := wifiRoot(t, strings.Replace(procWireless, "-52.", "206.", 1)).Wifi(); !signal.Known || signal.Value != -50 {
		t.Errorf("signal = %+v, want -50", signal)
	}
}

// With neither nl80211's answer nor the file, the supplicant says the signal.
func TestWifiSignalFromSupplicant(t *testing.T) {
	for name, c := range map[string]struct {
		out   string
		err   error
		known bool
	}{
		"joined":     {out: "RSSI=-42\nLINKSPEED=390\nNOISE=9999\nFREQUENCY=5180\nAVG_RSSI=-43\n", known: true},
		"not joined": {out: "FAIL\n"},
		"no value":   {out: "RSSI=-9999\nLINKSPEED=0\n"},
		"zero":       {out: "RSSI=0\n"},
		"no wpa_cli": {err: errors.New("exec: \"wpa_cli\": executable file not found in $PATH")},
	} {
		t.Run(name, func(t *testing.T) {
			fakeLink(t, 0, nl80211.ErrNotWireless)
			fakeWpa(t, c.out, c.err)
			signal, _, _ := wifiRoot(t, "").Wifi()
			if signal.Known != c.known || (c.known && signal.Value != -42) {
				t.Errorf("signal = %+v, want known %v", signal, c.known)
			}
		})
	}
}

// A radio whose link the kernel says is down has no signal, and neither the file nor the supplicant is asked
// for one. Up, or in a state that says nothing, it is nl80211 that lost it, and they are.
func TestWifiSignalWhenNotJoined(t *testing.T) {
	for state, known := range map[string]bool{"down": false, "dormant": false, "up": true, "unknown": true} {
		t.Run(state, func(t *testing.T) {
			fakeLink(t, 0, nl80211.ErrNotJoined)
			wpa := fakeWpa(t, "RSSI=-42\n", nil)
			r := wifiRoot(t, procWireless)
			dir := filepath.Join(r.Root, "sys/class/net/wlan0")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "operstate"), []byte(state+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if signal, _, _ := r.Wifi(); signal.Known != known || *wpa != 0 {
				t.Errorf("signal = %+v after %d wpa_cli runs, want known %v and none", signal, *wpa, known)
			}
		})
	}
}
