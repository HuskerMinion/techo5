package zigbee

import (
	"context"
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// How a client that has gone without a word is found out. A program that ends, however it ends, has its
// connection ended by its own machine at once. What is left is a machine that lost power or its network:
//
//   - idle, the kernel asks it (keepalive) after 15 s and then every 5 s, and ends the connection after 35 s;
//   - with something sent and not acknowledged, TCP_USER_TIMEOUT ends it after the same 35 s, where TCP
//     alone would go on for a quarter of an hour;
//   - another client at the door has it asked at once (alive).
var usual = net.KeepAliveConfig{Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 4}

const (
	deadAfter = 35 * time.Second

	// aliveWithin is how long a client asked to show it is there has. The kernel asks four times or more in
	// it, so a lost packet or two on Wi-Fi is not taken for a dead client.
	aliveWithin = 5 * time.Second
)

// watch has the kernel end c once its other end is gone.
func watch(c *net.TCPConn) error {
	if err := c.SetKeepAliveConfig(usual); err != nil {
		return err
	}
	return control(c, func(fd int) error {
		return unix.SetsockoptInt(fd, unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(deadAfter.Milliseconds()))
	})
}

// alive is whether the machine at the other end of c answers now. It is TCP that is asked, never the client
// program: nothing is sent on the connection.
func alive(ctx context.Context, c *net.TCPConn) bool {
	asked := time.Now()
	quick := net.KeepAliveConfig{Enable: true, Idle: time.Second, Interval: time.Second, Count: 9}
	if c.SetKeepAliveConfig(quick) != nil {
		return false // closed
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for time.Since(asked) < aliveWithin {
		select {
		case <-ctx.Done():
			return true // nobody is let in on the way out
		case <-tick.C:
		}
		var info *unix.TCPInfo
		err := control(c, func(fd int) (err error) {
			info, err = unix.GetsockoptTCPInfo(fd, unix.IPPROTO_TCP, unix.TCP_INFO)
			return err
		})
		if err != nil || info.State != unix.BPF_TCP_ESTABLISHED {
			return false
		}
		// Heard from since it was asked: how long ago the last data or acknowledgment came, less than how
		// long ago that was, with room for the kernel's clock ticks.
		heard := time.Duration(min(info.Last_data_recv, info.Last_ack_recv)) * time.Millisecond
		if heard+30*time.Millisecond < time.Since(asked) {
			_ = c.SetKeepAliveConfig(usual)
			return true
		}
	}
	return false
}

func control(c *net.TCPConn, f func(fd int) error) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var inner error
	if err := raw.Control(func(fd uintptr) { inner = f(int(fd)) }); err != nil {
		return err
	}
	return inner
}
