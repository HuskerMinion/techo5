//go:build dot && lidar

package zigbee

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spinel"
)

// The Echo Plus 2nd gen (lidar) carries a Silicon Labs EFR32MG12 Zigbee and Thread radio directly
// on UART2 (/dev/ttyS2, 115200 8N1, no flow control in the Gecko bootloader and Fire OS). It reuses
// the Echo 4th gen's feature/zigbee switch, state, Home Assistant peer allowlist, firewall doors,
// single-client server, and TCP port 6638, bridging clients directly to /dev/ttyS2 for Amazon's own
// radio firmware (Fire OS ships silabs/xncp-fw.gbl EmberZNet ASH/EZSP and dsr/zb_mux_rcp.gbl).
//
// Amazon's NCP firmware is on the chip as the unit is sold: a Zigbee coordinator speaking EZSP 7 over
// ASH, which Home Assistant's ZHA takes at socket://<device>:6638. Zigbee2MQTT's ember adapter wants EZSP 13
// or later and does not. The control lines are radio_lidar.go's.
const (
	serialPath     = "/dev/ttyS2"
	serialBaud     = unix.B115200
	efr32GPIOChip  = "/dev/gpiochip0"
	efr32SWCLKLine = 1
	efr32ResetLine = 13

	sayNoLines = "The radio's control lines could not be taken."

	sayNoSerial = "The radio serial port (/dev/ttyS2) is not present on this device."
	saySerial   = "The radio serial port (/dev/ttyS2) could not be opened."
)

func defaultFeature() *Feature {
	f := build(serialPath, func() (net.Listener, error) { return net.Listen("tcp", ":"+Port) })
	f.checkRadio = func(ctx context.Context) (string, string) {
		if err := wakeRadio(); err != nil {
			return sayNoLines, err.Error()
		}
		if problem, err := useFirmware(ctx, config.Get().Zigbee.Thread); err != nil {
			return problem, err.Error()
		}
		return checkSerial(ctx, serialPath)
	}
	f.mode = &esphome.Select{
		Base: esphome.Base{ObjectID: "radio_protocol", Name: "Radio protocol", Icon: "mdi:radio-tower",
			Category: esphome.CategoryConfig},
		Options: []string{protocolZigbee, protocolThread},
		OnCommand: func(v string) {
			if err := f.SetProtocol(v); err != nil {
				slog.Error("saving the radio's protocol failed", "err", err)
			}
		},
	}
	f.srv.relayConn = func(ctx context.Context, conn net.Conn, _ *spinel.Counters) ending {
		return relaySerial(ctx, conn, serialPath)
	}
	return f
}

// checkSerial verifies that the EFR32 UART exists, is not held by another process, and accepts raw
// 115200 8N1 termios configuration.
func checkSerial(_ context.Context, path string) (problem, detail string) {
	f, problem, err := openSerial(path)
	if err != nil {
		return problem, err.Error()
	}
	_ = f.Close()
	return "", ""
}

// openSerial opens path in non-blocking mode so Go's runtime poller can unblock Read on Close,
// acquires an exclusive non-blocking flock so no two processes share the radio, and configures raw
// 115200 8N1 with no hardware or software flow control.
func openSerial(path string) (*os.File, string, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, sayNoSerial, err
		}
		if errors.Is(err, unix.EBUSY) {
			return nil, sayInUse, err
		}
		return nil, saySerial, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, sayInUse, err
		}
		return nil, saySerial, err
	}
	if err := configureSerial(fd); err != nil {
		_ = unix.Close(fd)
		return nil, saySerial, err
	}
	// What the radio said to whoever had it before is not the next client's.
	_ = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIOFLUSH)
	return os.NewFile(uintptr(fd), path), "", nil
}

func configureSerial(fd int) error {
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return err
	}
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF | unix.IXANY
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.CSTOPB | unix.CRTSCTS | unix.CBAUD
	t.Cflag |= unix.CS8 | unix.CREAD | unix.CLOCAL | serialBaud
	t.Ispeed = serialBaud
	t.Ospeed = serialBaud
	t.Cc[unix.VMIN] = 1
	t.Cc[unix.VTIME] = 0
	return unix.IoctlSetTermios(fd, unix.TCSETS, t)
}

// relaySerial bridges conn directly to the EFR32 serial port at path until either side closes,
// ctx ends, or the radio fails to answer within firstWithin after the client speaks.
func relaySerial(ctx context.Context, conn net.Conn, path string) ending {
	defer conn.Close()
	port, problem, err := openSerial(path)
	if err != nil {
		return ending{program: true, problem: problem, detail: err.Error()}
	}
	return relayStream(ctx, conn, port)
}

// relayStream copies bytes both ways between conn and port, wiping buffers after each read/write
// (pump) and closing both ends cleanly when either finishes or ctx is canceled.
func relayStream(ctx context.Context, conn net.Conn, port io.ReadWriteCloser) ending {
	defer conn.Close()
	defer port.Close()

	mctx, stopMute := context.WithCancel(ctx)
	defer stopMute()

	started := time.Now()
	toRadio, toClient := make(chan error, 1), make(chan error, 1)
	doneRadio, doneClient := make(chan struct{}), make(chan struct{})
	out := &noting{w: port}
	asked, answered := newMark(out), newMark(conn)

	go func() {
		defer close(doneRadio)
		toRadio <- pump(asked, conn)
	}()
	go func() {
		defer close(doneClient)
		toClient <- pump(answered, port)
	}()

	var e ending
	select {
	case err := <-toClient:
		if ctx.Err() == nil {
			e.program = true
			if err != nil {
				e.detail = err.Error()
			}
		}
	case <-toRadio:
		// The radio not taking what the client said is the radio's failure; the client gone is not.
		if out.err != nil && ctx.Err() == nil {
			e.program, e.detail = true, out.err.Error()
		}
	case <-mute(mctx, asked, answered):
		if ctx.Err() == nil {
			e.program, e.problem = true, saySlow
		}
	}

	e.ran = time.Since(started)
	e.silent = !answered.is()
	_ = conn.Close()
	_ = port.Close()
	<-doneRadio
	<-doneClient
	return e
}

// noting is a writer that keeps the error of the write that failed.
type noting struct {
	w   io.Writer
	err error
}

func (n *noting) Write(p []byte) (int, error) {
	k, err := n.w.Write(p)
	if err != nil {
		n.err = err
	}
	return k, err
}
