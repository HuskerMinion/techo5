//go:build linux

package ble

import (
	"context"
	"strings"
	"syscall"
	"testing"
)

// readFailing runs the reader of a radio whose every read fails, as the socket's does once its hci0 is
// gone, until it ends. It reports how often the proxy was asked to start the scan again.
func readFailing(t *testing.T, ctx context.Context, kernel bool) int {
	t.Helper()
	var p [2]int
	if err := syscall.Pipe(p[:]); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Close(p[0]); _ = syscall.Close(p[1]) }()

	asked := 0
	defer PowerCycled.Listen(func(struct{}) { asked++ })()

	r := &Radio{fd: p[1], kernel: kernel, open: true, scanning: true}
	r.read(ctx, func(Advertisement) {}, nil, make(chan []byte, 1))
	return asked
}

// btbridge starting over takes hci0 with it. The reader ends there, and nothing is heard again until
// something starts the radio on the new one.
func TestLosingHCI0AsksForTheScanAgain(t *testing.T) {
	if n := readFailing(t, context.Background(), true); n != 1 {
		t.Fatalf("asked for the scan %d times, want once", n)
	}
}

// Neither a Stop nor the node asks: on the node, stopping a controller that no longer answers could
// wait forever.
func TestOnlyALostHCI0AsksForTheScanAgain(t *testing.T) {
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if n := readFailing(t, stopped, true); n != 0 {
		t.Errorf("a stopped reader asked for the scan %d times", n)
	}
	if n := readFailing(t, context.Background(), false); n != 0 {
		t.Errorf("a reader on the node asked for the scan %d times", n)
	}
}

// While btbridge starts over there is no hci0, and the node is btbridge's: a radio that was on hci0
// waits for it to come back, and does not open the node.
func TestARadioOnHCI0StaysOffTheNode(t *testing.T) {
	if viaKernel() {
		t.Skip("this machine has an hci0")
	}
	r := &Radio{fd: -1, kernel: true}
	fd, err := r.openController()
	if err == nil {
		_ = syscall.Close(fd)
		t.Fatal("opened a controller with no hci0")
	}
	if strings.Contains(err.Error(), Node) {
		t.Fatalf("went for the node: %v", err)
	}
	if !r.kernel {
		t.Fatal("the next try would go for the node")
	}
}
