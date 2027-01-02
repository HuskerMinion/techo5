//go:build linux

package btbridge

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The descriptor's bit has to land where the kernel looks for it on this build's word size. A
// descriptor past the first 32 is the one fd/32 indexing got wrong on a 64-bit build.
func TestSelectSeesTheDescriptorItWasGiven(t *testing.T) {
	var p [2]int
	if err := unix.Pipe(p[:]); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(p[0])
	defer unix.Close(p[1])
	const high = 100
	if err := unix.Dup3(p[0], high, unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(high)

	if selectRead(high, 10*time.Millisecond) {
		t.Fatal("an empty pipe was readable")
	}
	if _, err := unix.Write(p[1], []byte{1}); err != nil {
		t.Fatal(err)
	}
	if !selectRead(high, time.Second) {
		t.Fatal("a pipe with a byte in it was not readable")
	}
}

func TestSetBdaddrFramesFragmentedReply(t *testing.T) {
	// Keep the stp end blocking so the test verifies select() runs before Read
	// and handles an unrelated event plus a split Command Complete.
	for _, tc := range []struct {
		name    string
		status  byte
		wantErr string
	}{
		{"ok", 0x00, ""},
		{"controller error", 0x12, "controller status 0x12"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fds[0])
			if err := unix.SetNonblock(fds[1], true); err != nil {
				unix.Close(fds[1])
				t.Fatal(err)
			}
			peer := os.NewFile(uintptr(fds[1]), "peer")
			defer peer.Close()

			done := make(chan error, 1)
			go func() { done <- setBdaddr(fds[0], "010203040506", false) }()

			cmd := make([]byte, 10)
			if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(peer, cmd); err != nil {
				t.Fatalf("reading Set_BD_ADDR command: %v", err)
			}
			wantCmd := []byte{0x01, 0x1a, 0xfc, 0x06, 0x06, 0x05, 0x04, 0x03, 0x02, 0x01}
			if !bytes.Equal(cmd, wantCmd) {
				t.Fatalf("command = %x, want %x", cmd, wantCmd)
			}

			// Let select() time out at least once before sending an unrelated
			// event and a split Command Complete for 0xFC1A.
			time.Sleep(60 * time.Millisecond)
			unrelated := []byte{0x04, 0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}
			reply := []byte{0x04, 0x0e, 0x04, 0x01, 0x1a, 0xfc, tc.status}
			if _, err := peer.Write(append(unrelated, reply[:3]...)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
			if _, err := peer.Write(reply[3:]); err != nil {
				t.Fatal(err)
			}

			select {
			case err := <-done:
				if tc.wantErr == "" {
					if err != nil {
						t.Fatalf("setBdaddr returned error: %v", err)
					}
				} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("setBdaddr error = %v, want %q", err, tc.wantErr)
				}
			case <-time.After(time.Second):
				t.Fatal("setBdaddr timed out waiting for framed reply")
			}
		})
	}
}

func TestHardwareErrorForwardsAndExits(t *testing.T) {
	hwErr := []byte{0x04, 0x10, 0x01, 0x05}
	normal := []byte{0x04, 0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}

	t.Run("stp exits after forwarding hardware error", func(t *testing.T) {
		stpR, stpW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer stpR.Close()
		defer stpW.Close()

		vhciR, vhciW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer vhciR.Close()
		defer vhciW.Close()
		if err := vhciR.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}

		done := make(chan error, 1)
		go func() { done <- stpToVhci(int(stpR.Fd()), vhciW, -1, false, false, true, false) }()

		// Stay idle past one select() timeout so the blocking fd is only read once data arrives.
		select {
		case err := <-done:
			t.Fatalf("bridge exited while idle: %v", err)
		case <-time.After(70 * time.Millisecond):
		}

		if _, err := stpW.Write(normal); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(normal))
		if _, err := io.ReadFull(vhciR, got); err != nil || !bytes.Equal(got, normal) {
			t.Fatalf("forwarded %x, want %x: %v", got, normal, err)
		}

		if _, err := stpW.Write(hwErr); err != nil {
			t.Fatal(err)
		}
		gotErr := make([]byte, len(hwErr))
		if _, err := io.ReadFull(vhciR, gotErr); err != nil || !bytes.Equal(gotErr, hwErr) {
			t.Fatalf("forwarded %x, want %x: %v", gotErr, hwErr, err)
		}

		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "hardware error event (code 0x05)") {
				t.Fatalf("bridge exit error = %v, want hardware error", err)
			}
		case <-time.After(time.Second):
			t.Fatal("bridge did not exit after STP hardware error")
		}
	})

	t.Run("uart keeps running after hardware error", func(t *testing.T) {
		stpR, stpW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer stpR.Close()
		defer stpW.Close()

		vhciR, vhciW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer vhciR.Close()
		defer vhciW.Close()
		if err := vhciR.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}

		done := make(chan error, 1)
		go func() { done <- stpToVhci(int(stpR.Fd()), vhciW, -1, false, false, false, false) }()

		if _, err := stpW.Write(hwErr); err != nil {
			t.Fatal(err)
		}
		gotErr := make([]byte, len(hwErr))
		if _, err := io.ReadFull(vhciR, gotErr); err != nil || !bytes.Equal(gotErr, hwErr) {
			t.Fatalf("forwarded %x, want %x: %v", gotErr, hwErr, err)
		}

		if _, err := stpW.Write(normal); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(normal))
		if _, err := io.ReadFull(vhciR, got); err != nil || !bytes.Equal(got, normal) {
			t.Fatalf("forwarded %x after hardware error, want %x: %v", got, normal, err)
		}

		select {
		case err := <-done:
			t.Fatalf("uart bridge exited on hardware error: %v", err)
		default:
		}
		// Close vhciR and write one more packet so the goroutine exits cleanly.
		_ = vhciR.Close()
		_, _ = stpW.Write(normal)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("uart bridge goroutine did not exit on vhci close")
		}
	})
}
