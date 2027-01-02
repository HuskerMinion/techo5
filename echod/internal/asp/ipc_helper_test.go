//go:build linux

package asp

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"strconv"
	"testing"
	"time"
)

// The Go test executable doubles as a real, independently launched child.
// It exercises production FD3 exec, READY, pipes, cancellation, deadlines and
// ownership without a C compiler or prebuilt helper. The C wire integration
// suite is separate; this is not a substitute for C conformance.
func TestMain(m *testing.M) {
	if os.Getenv("ASP_TEST_CHILD") == "1" {
		os.Exit(runIPCChild())
	}
	os.Exit(m.Run())
}

func selfExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func runIPCChild() int {
	mode := os.Getenv("ASP_TEST_BEHAVIOR")
	if mode == "start-wait" {
		// Says it runs, then never READY: far past any time the tests allow for a start given up.
		if path := os.Getenv("ASP_TEST_STARTED"); path != "" {
			if os.WriteFile(path+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600) != nil || os.Rename(path+".tmp", path) != nil {
				return 6
			}
		}
		time.Sleep(5 * time.Minute)
		return 0
	}
	var header [HeaderSize]byte
	if _, err := io.ReadFull(os.Stdin, header[:]); err != nil {
		return 2
	}
	size := binary.LittleEndian.Uint32(header[8:12])
	if string(header[:4]) != Magic || size < HeaderSize || size > MaxDescriptorSize {
		return 3
	}
	// Read the exact physical geometry descriptor, rather than assuming a frame size.
	wire := make([]byte, int(size)-HeaderSize)
	if _, err := io.ReadFull(os.Stdin, wire); err != nil {
		return 4
	}
	if mode == "bad-ready" {
		_, _ = os.Stdout.Write([]byte{0x11})
		return 2
	}
	if mode == "echo-a5" || mode == "echo-a6" {
		ready := ReadyByte
		if mode == "echo-a6" {
			ready = ReadyStateByte
		}
		if _, err := os.Stdout.Write([]byte{ready}); err != nil {
			return 5
		}
		return runEchoChild(mode == "echo-a6", int(binary.LittleEndian.Uint32(header[12:16])))
	}
	if _, err := os.Stdout.Write([]byte{ReadyByte}); err != nil {
		return 5
	}
	if mode == "exit" {
		return 2
	}
	if mode == "short" {
		_, _ = os.Stdout.Write(make([]byte, 10))
		return 2
	}
	if mode == "sleep" {
		time.Sleep(5 * time.Minute) // longer than any test waits for it to be ended
		return 0
	}
	payload := make([]byte, int(binary.LittleEndian.Uint32(header[12:16])))
	if mode == "stagger" {
		if _, err := io.ReadFull(os.Stdin, payload); err != nil {
			return 6
		}
		time.Sleep(3 * time.Second)
		_, _ = os.Stdout.Write(make([]byte, 320))
		time.Sleep(3 * time.Second)
		_, _ = os.Stdout.Write(make([]byte, 320))
		return 0
	}
	for n := 0; ; n++ {
		if _, err := io.ReadFull(os.Stdin, payload); err != nil {
			return 0
		}
		frame := bytes.Repeat([]byte{byte(n + 1)}, OutputBytes)
		if n == 0 {
			clear(frame[:128])
		}
		if _, err := os.Stdout.Write(frame); err != nil {
			return 0
		}
	}
}

// runEchoChild answers each exchange with a frame whose first four bytes are the first four bytes it
// read (the state header for 0xA6, else the start of the PCM), and byte 4 is 1 when
// TECHO5_ASP_STATE=1 is in its environment.
func runEchoChild(state bool, payloadSize int) int {
	for {
		head := make([]byte, 4)
		if state {
			if _, err := io.ReadFull(os.Stdin, head); err != nil {
				return 0
			}
		}
		payload := make([]byte, payloadSize)
		if _, err := io.ReadFull(os.Stdin, payload); err != nil {
			return 0
		}
		if !state {
			copy(head, payload)
		}
		frame := make([]byte, OutputBytes)
		copy(frame, head)
		if os.Getenv("TECHO5_ASP_STATE") == "1" {
			frame[4] = 1
		}
		if _, err := os.Stdout.Write(frame); err != nil {
			return 0
		}
	}
}
