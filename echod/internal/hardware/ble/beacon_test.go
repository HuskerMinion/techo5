//go:build linux

package ble

import (
	"bytes"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

var testBeacon = []byte{0x02, 0x01, 0x06}

// restarted is what a radio writes to start over once its beacon is off: the scan, and the beacon after it.
func restarted(scanning bool) [][]byte {
	var out [][]byte
	if scanning {
		out = append(out,
			packet(cmdLEScanEnable, []byte{0x00, 0x00}),
			packet(cmdLEScanParams, scanParams(true)),
			packet(cmdLEScanEnable, []byte{0x01, 0x00}))
	}
	return append(out,
		packet(cmdLEAdvertisingParams, beaconParams()),
		packet(cmdLEAdvertisingData, adData(testBeacon)),
		packet(cmdLEAdvertisingEnable, []byte{0x01}))
}

func wantWritten(t *testing.T, what string, peer int, want [][]byte) {
	t.Helper()
	got := written(peer)
	if len(got) != len(want) {
		t.Fatalf("%s wrote %x, want %x", what, got, want)
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("%s: command %d = %x, want %x", what, i, got[i], want[i])
		}
	}
}

func feed(t *testing.T, r *Radio, packets ...[]byte) {
	t.Helper()
	if _, err := r.parse(bytes.Join(packets, nil), func(Advertisement) {}); err != nil {
		t.Fatal(err)
	}
}

func quickRetake(t *testing.T) {
	was := retakeAfter
	retakeAfter = 20 * time.Millisecond
	t.Cleanup(func() { retakeAfter = was })
}

// The kernel turns advertising off to connect a device and leaves it off. The proxy's connections are
// made under a Pause, whose resume sends the beacon again.
func TestTheBeaconComesBackAfterAPause(t *testing.T) {
	quickRetake(t)
	r, peer := pausedRadio(t, true)
	r.beacon = testBeacon

	resume := r.Pause()
	wantWritten(t, "pausing", peer, [][]byte{packet(cmdLEScanEnable, []byte{0x00, 0x00})})
	feed(t, r, packet(cmdLEAdvertisingEnable, []byte{0x00}))
	time.Sleep(60 * time.Millisecond)
	wantWritten(t, "the timer under a Pause", peer, nil)
	resume()
	wantWritten(t, "resuming", peer, restarted(true))
	if r.beaconOff {
		t.Fatal("the beacon still counts as off")
	}
}

// A connection made without the proxy's Pause: the beacon waits for it to be made, and comes back on a
// radio that is not scanning too.
func TestTheBeaconIsTakenBackFromTheKernel(t *testing.T) {
	// In a bubble, whose clock moves only when everything in it waits: a busy machine changes no times here.
	synctest.Test(t, func(t *testing.T) {
		for _, scanning := range []bool{true, false} {
			quickRetake(t)
			r, peer := pausedRadio(t, scanning)
			r.beacon = testBeacon

			feed(t, r, packet(cmdLEAdvertisingEnable, []byte{0x00}), packet(cmdLECreateConnection, make([]byte, 25)))
			time.Sleep(60 * time.Millisecond)
			wantWritten(t, "a radio while the kernel connects", peer, nil)
			feed(t, r, append([]byte{h4Event, evtLEMeta, 19, leConnectionComplete}, make([]byte, 18)...))
			time.Sleep(80 * time.Millisecond)
			wantWritten(t, "taking the beacon back", peer, restarted(scanning))
		}
	})
}

// A controller that refuses the beacon beside a connection is asked again when one ends, not before.
func TestARefusedBeaconWaitsForADisconnect(t *testing.T) {
	// In a bubble, whose clock moves only when everything in it waits: a busy machine changes no times here.
	synctest.Test(t, func(t *testing.T) {
		quickRetake(t)
		r, peer := pausedRadio(t, true)
		r.beacon = testBeacon

		feed(t, r, []byte{h4Event, evtCommandComplete, 4, 1, cmdLEAdvertisingEnable & 0xff, cmdLEAdvertisingEnable >> 8, 0x0c})
		time.Sleep(60 * time.Millisecond)
		wantWritten(t, "a refusal", peer, nil)

		disconnected := []byte{h4Event, evtDisconnectionComplete, 4, 0, 0x40, 0, 0x13}
		feed(t, r, disconnected)
		time.Sleep(80 * time.Millisecond)
		wantWritten(t, "a disconnect", peer, restarted(true))

		// The beacon is on again: the next disconnect is no reason to act.
		feed(t, r, disconnected)
		time.Sleep(60 * time.Millisecond)
		wantWritten(t, "a later disconnect", peer, nil)
	})
}

// A beacon still on is turned off while the scan starts.
func TestABeaconStillOnIsOffWhileTheScanStarts(t *testing.T) {
	r, peer := pausedRadio(t, true)
	r.beacon = testBeacon

	r.Pause()()
	want := append([][]byte{
		packet(cmdLEScanEnable, []byte{0x00, 0x00}),
		packet(cmdLEAdvertisingEnable, []byte{0x00}),
	}, restarted(true)...)
	wantWritten(t, "a Pause with the beacon on", peer, want)
	if r.beaconOff {
		t.Fatal("the beacon still counts as off")
	}
}

// A controller may answer turning advertising off with Command Disallowed when it is off already. The
// kernel has turned it off here, so the radio must not ask again: the refusal would count as the beacon's,
// and every later disconnect would start the scan and the beacon over.
func TestARefusedOffIsNotTakenForTheBeacons(t *testing.T) {
	quickRetake(t)
	r, peer := pausedRadio(t, true)
	r.beacon = testBeacon

	// answer replies to what the radio wrote as such a controller does, advertising being off.
	answer := func() {
		on := false
		for _, pkt := range written(peer) {
			if !bytes.Equal(pkt[:3], packet(cmdLEAdvertisingEnable, nil)[:3]) {
				continue
			}
			status := byte(0x00)
			if pkt[4] == 0x00 && !on {
				status = 0x0c
			}
			on = pkt[4] == 0x01
			feed(t, r, []byte{h4Event, evtCommandComplete, 4, 1, pkt[1], pkt[2], status})
		}
		if !on {
			t.Fatal("the beacon was not turned on again")
		}
	}

	feed(t, r, packet(cmdLEAdvertisingEnable, []byte{0x00}))
	time.Sleep(80 * time.Millisecond)
	answer()

	for range 2 {
		feed(t, r, []byte{h4Event, evtDisconnectionComplete, 4, 0, 0x40, 0, 0x13})
		time.Sleep(60 * time.Millisecond)
		wantWritten(t, "a disconnect with the beacon on", peer, nil)
	}
}

// A restart that fails after turning advertising off leaves the beacon to be tried again.
func TestAFailedRestartIsTriedAgain(t *testing.T) {
	quickRetake(t)
	r, peer := pausedRadio(t, true)
	r.beacon = testBeacon

	// Room for one more command: a full socket, with one packet read from it.
	if err := syscall.SetNonblock(r.fd, true); err != nil {
		t.Fatal(err)
	}
	for {
		if err := write(r.fd, cmdLEAdvertisingEnable, []byte{0x00}); err != nil {
			break
		}
	}
	if _, err := syscall.Read(peer, make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	err := r.restart()
	off := r.beaconOff
	r.mu.Unlock()
	if err == nil {
		t.Fatal("the restart did not fail")
	}
	if !off {
		t.Fatal("the beacon counts as on after a failed restart")
	}

	written(peer)
	feed(t, r, []byte{h4Event, evtDisconnectionComplete, 4, 0, 0x40, 0, 0x13})
	time.Sleep(80 * time.Millisecond)
	wantWritten(t, "the next disconnect", peer, restarted(true))
}

// A radio that sends no beacon leaves advertising to whoever turned it off.
func TestAdvertisingIsLeftAloneWithoutABeacon(t *testing.T) {
	quickRetake(t)
	r, peer := pausedRadio(t, true)
	feed(t, r, packet(cmdLEAdvertisingEnable, []byte{0x00}))
	time.Sleep(60 * time.Millisecond)
	wantWritten(t, "a radio without a beacon", peer, nil)
}
