package wifi

import (
	"io"
	"strings"
	"syscall"
	"testing"
	"time"
)

// records is /dev/kmsg as a reader: one record a read, an EPIPE where one was overwritten.
type records struct{ recs []any }

func (r *records) Read(b []byte) (int, error) {
	if len(r.recs) == 0 {
		return 0, io.EOF
	}
	next := r.recs[0]
	r.recs = r.recs[1:]
	if err, ok := next.(error); ok {
		return 0, err
	}
	return copy(b, next.(string)), nil
}

func TestTheKernelsLinkLinesAreKeptAsTheyAreLogged(t *testing.T) {
	kernelTail.Lock()
	kernelTail.lines = nil
	kernelTail.Unlock()

	var recs []any
	recs = append(recs, "6,100,5000,-;wlan0: some other line\n", syscall.EPIPE)
	for i := range 10 {
		recs = append(recs, "6,"+string(rune('a'+i))+",5001,-;RSN: handshake "+string(rune('a'+i))+" [ssid:Home Net]\n SUBSYSTEM=net\n")
	}
	followKmsg(&records{recs: recs})

	got := kernelLines()
	if len(got) != kernelKept {
		t.Fatalf("kept %d lines, want %d: %q", len(got), kernelKept, got)
	}
	if !strings.HasSuffix(got[len(got)-1], "handshake j [ssid:<ssid>]") || !strings.Contains(got[0], "handshake c") {
		t.Errorf("not the last %d, oldest first: %q", kernelKept, got)
	}
	for _, l := range got {
		if strings.Contains(l, "Home Net") || strings.Contains(l, "SUBSYSTEM") {
			t.Errorf("kept %q", l)
		}
	}
}

func TestAKmsgRecordsMessageIsItsFirstLine(t *testing.T) {
	if got := kmsgMessage("6,1,2,-;hello there\n KEY=value\n"); got != "hello there" {
		t.Errorf("got %q", got)
	}
	if got := kmsgMessage("no prefix"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestCSABlockedTracksAndClearsFromKmsg(t *testing.T) {
	prevNow := kmsgNow
	t.Cleanup(func() {
		kmsgNow = prevNow
		kernelTail.Lock()
		kernelTail.lines = nil
		kernelTail.csaBlockedAt = time.Time{}
		kernelTail.Unlock()
	})
	kernelTail.Lock()
	kernelTail.lines = nil
	kernelTail.csaBlockedAt = time.Time{}
	kernelTail.Unlock()

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	kmsgNow = func() time.Time { return now }

	if _, ok := CSABlocked(); ok {
		t.Fatalf("CSABlocked reported true before any CSA line")
	}

	followKmsg(&records{recs: []any{
		"6,10,100,-;[wlan]aisFsm:(AIS INFO) [CSA] TxAllowed = FALSE\n",
	}})
	at, ok := CSABlocked()
	if !ok || !at.Equal(now) {
		t.Fatalf("CSABlocked = (%v, %v), want (%v, true)", at, ok, now)
	}

	for _, clearer := range []string{
		"6,11,101,-;[wlan]qmSetStaRecTxAllowed:(QM INFO) Set StaRec TxAllowed[1]\n",
		"6,12,102,-;[wlan]aisFsm:(AIS INFO) [CSA] TxAllowed = TRUE\n",
		"6,13,103,-;[wlan]kalIndicateStatusAndComplete: wlan0 netif_carrier_off\n",
		"6,14,104,-;[wlan]mtk_cfg80211_deauth: deauth\n",
	} {
		now = now.Add(time.Minute)
		followKmsg(&records{recs: []any{
			"6,20,200,-;[wlan]aisFsm:(AIS INFO) [CSA] TxAllowed = FALSE\n",
		}})
		if _, ok := CSABlocked(); !ok {
			t.Fatalf("CSABlocked did not set before testing %q", clearer)
		}
		followKmsg(&records{recs: []any{clearer}})
		if at, ok := CSABlocked(); ok {
			t.Errorf("line %q did not clear CSABlocked (still %v)", clearer, at)
		}
	}
}
