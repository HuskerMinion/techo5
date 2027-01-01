//go:build linux

package nl80211

import (
	"errors"
	"fmt"
	"net"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// Signal is how well the radio behind iface hears the access point it is joined to, in dBm.
// ErrNotWireless where cfg80211 does not know the interface, ErrNotJoined where it is joined to
// nothing, ErrNoSignal where the driver does not say.
func Signal(iface string) (int, error) {
	dev, err := net.InterfaceByName(iface)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNotWireless, err)
	}
	s, err := dial()
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNotWireless, err)
	}
	defer s.close()
	return signal(s, dev.Index)
}

// notWireless reads a refusal: no such family, no such device or no such command is a radio cfg80211
// does not run; anything else is passed on as it is.
func notWireless(err error) error {
	if err == nil || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENODEV) || unsupported(err) {
		return ErrNotWireless
	}
	return err
}

func unsupported(err error) bool {
	return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOSYS)
}

// sock is a generic netlink socket of one question's own.
type sock struct{ fd int }

var seq atomic.Uint32

// replyWait is how long an answer is waited for: the kernel answers at once, and a reading must never
// hold up whoever asked for it.
var replyWait = unix.Timeval{Sec: 2}

func dial() (*sock, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_GENERIC)
	if err != nil {
		return nil, err
	}
	if err := unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &replyWait)
	return &sock{fd: fd}, nil
}

func (s *sock) close() { _ = unix.Close(s.fd) }

// ask sends one request and collects its answers: one message, or with nlmDump every part up to the
// one that says done. An error the kernel answers with is returned as its errno.
func (s *sock) ask(family uint16, flags uint16, cmd uint8, payload []byte) ([][]byte, error) {
	n := seq.Add(1)
	dump := flags&nlmDump == nlmDump
	if !dump {
		flags |= nlmAck
	}
	if err := unix.Sendto(s.fd, request(family, flags, n, cmd, payload), 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}
	var out [][]byte
	buf := make([]byte, 64<<10)
	for {
		got, _, err := unix.Recvfrom(s.fd, buf, 0)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		b := buf[:got]
		for len(b) >= nlmsgHdrLen {
			l := int(order.Uint32(b))
			if l < nlmsgHdrLen || l > len(b) {
				return nil, errors.New("nl80211: a short netlink message")
			}
			kind, mseq, body := order.Uint16(b[4:]), order.Uint32(b[8:]), b[nlmsgHdrLen:l]
			b = b[min(align(l), len(b)):]
			if mseq != n {
				continue
			}
			switch kind {
			case nlmsgDone:
				return out, nil
			case nlmsgError:
				if len(body) < 4 {
					return nil, errors.New("nl80211: a short netlink error")
				}
				if code := int32(order.Uint32(body)); code != 0 {
					return nil, unix.Errno(-code)
				}
				// The acknowledgement: what was asked for has all come.
				return out, nil
			default:
				if len(body) >= genlHdrLen {
					out = append(out, append([]byte(nil), body[genlHdrLen:]...))
				}
			}
		}
	}
}
