package zigbee

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spinel"
)

// programPath is the root filesystem's (techo5-dot, tools/linux/rootfs-laser): "check" says whether this unit
// has what the radio needs, "run" is the radio on its standard input and output.
const programPath = "/usr/local/sbin/techo5-rcp"

// What techo5-rcp exits with, besides 0.
const (
	exitOther   = 1 // something else; ot-rcp's own failures too
	exitMissing = 3 // files it needs are not on this unit
	exitDriver  = 4 // the radio's driver will not load
	exitInUse   = 5 // something else has the radio
)

// saysBefore is what techo5-rcp begins its one plain sentence with, the last line it says.
const saysBefore = "techo5-rcp: "

// What is wrong, in the words Home Assistant and the setup page show.
const (
	sayNoProgram = "This version of the device's system has no radio program. Update the device."
	sayMissing   = "Files the radio needs are missing from this device's Fire OS."
	sayDriver    = "The radio's driver does not load."
	sayCheck     = "The radio could not be checked."
	saySlow      = "The radio did not answer in time."
	sayQuick     = "The radio stops as soon as it starts. It is tried again when Home Assistant connects."
	sayStuck     = "The radio does not stop. Restart the device."
	sayInUse     = "Something else on this device is using the radio."
	sayShut      = "The device's firewall did not let Home Assistant in to the radio."
	sayPort      = "Port 6638 is in use by something else on this device."
)

// Timings; variables, for tests.
var (
	checkWithin = 30 * time.Second // loading the driver takes a moment

	// closeWithin is how long the program has to end by itself once its input is closed, stopWithin how long
	// once it is asked to (SIGTERM), and killWithin how long the kernel has to end it after that (SIGKILL):
	// one stuck in the driver may never go.
	closeWithin = 2500 * time.Millisecond
	stopWithin  = 2 * time.Second
	killWithin  = 5 * time.Second

	// firstWithin is how long the program may take before it says anything. The first run ever copies the
	// radio's files out of the unit's Fire OS, which may take half a minute; a client that gives up during it does not
	// have the copy stopped, or it would be begun again for ever.
	firstWithin = time.Minute

	// drainWithin is how long what a program said last has to reach the client once it has stopped.
	drainWithin = time.Second
)

// command is techo5-rcp with arg, in a process group of its own so that whatever it started goes with it.
func command(path, arg string) (*exec.Cmd, *tail) {
	cmd := exec.Command(path, arg)
	cmd.Env = ownca.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	said := &tail{}
	cmd.Stderr = said
	cmd.WaitDelay = time.Second // for a child of its own still holding standard error
	return cmd, said
}

func killGroup(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// check asks the program whether this unit has all the radio needs. It answers what to show, nothing when
// all is well, and what the program said, for the log.
func check(ctx context.Context, path string) (problem, detail string) {
	cmd, said := command(path, "check")
	if err := cmd.Start(); err != nil {
		return startProblem(err), err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit := time.NewTimer(checkWithin)
	defer limit.Stop()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, exec.ErrWaitDelay) {
			return "", ""
		}
		return exitProblem(cmd, said, sayCheck), err.Error() + ": " + said.String()
	case <-ctx.Done():
	case <-limit.C:
		problem = saySlow
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(stopWithin):
		killGroup(cmd)
	}
	return problem, said.String()
}

func startProblem(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return sayNoProgram
	}
	return sayCheck
}

// exitProblem is what a program that has ended says is wrong: techo5-rcp's own sentence for the exit codes
// that come with one, ours if it said none. otherwise is for the rest.
func exitProblem(cmd *exec.Cmd, said *tail, otherwise string) string {
	if cmd.ProcessState == nil {
		return otherwise
	}
	ours := otherwise
	switch cmd.ProcessState.ExitCode() {
	case exitMissing:
		ours = sayMissing
	case exitDriver:
		ours = sayDriver
	case exitInUse:
		ours = sayInUse
	case exitOther:
	default:
		return otherwise
	}
	s, ok := strings.CutPrefix(said.String(), saysBefore)
	if s = strings.TrimSpace(s); !ok || s == "" {
		return ours
	}
	r, n := utf8.DecodeRuneInString(s)
	s = string(unicode.ToUpper(r)) + s[n:]
	if len(s) > 200 { // a state in Home Assistant holds 255
		s = strings.ToValidUTF8(s[:200], "") + "…"
	} else if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// ending is how a client's turn at the radio went.
type ending struct {
	program bool          // the program ended it, not the client or the switch
	silent  bool          // the program never said anything
	ran     time.Duration // how long the program ran before anything ended
	problem string        // what the program's exit says is wrong, if it does
	detail  string        // for the log
	thread  spinel.Stats  // what was done for a Thread network
	reaped  chan struct{} // closed once the program is gone; nil if it never started
	stuck   bool          // it was not gone when relay gave up waiting
}

// relay runs the program for conn and copies both ways, through lib/spinel for what Thread needs of the radio
// and it lacks, until the client or the program ends or ctx does. Then both are ended: the connection and the
// program's standard input are closed, which a sound program ends on; one that does not is asked to stop, and
// then killed. The process
// started is the program itself all along (techo5-rcp becomes ot-rcp), so that is the one to signal. conn is
// closed when it returns.
func relay(ctx context.Context, conn net.Conn, path string, used *spinel.Counters) (e ending) {
	defer conn.Close()
	cmd, said := command(path, "run")
	in, err := cmd.StdinPipe()
	if err != nil {
		return ending{program: true, detail: err.Error()}
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return ending{program: true, detail: err.Error()}
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return ending{program: true, problem: startProblem(err), detail: err.Error()}
	}

	// Each way says who ended it: the program, or the client.
	toProgram, toClient := make(chan bool, 1), make(chan bool, 1)
	bridge := spinel.New(used, conn, in)
	asked, answered := newMark(bridge.FromHost()), newMark(bridge.FromRadio())
	var both sync.WaitGroup
	both.Add(2)
	go func() {
		defer both.Done()
		err := pump(asked, conn)
		toProgram <- errors.Is(err, syscall.EPIPE)
	}()
	go func() {
		defer both.Done()
		err := pump(answered, out)
		toClient <- err == nil // the program closed its output; any error is the client's end
	}()

	over := make(chan spinel.Stats, 1)
	go func() {
		both.Wait()
		over <- bridge.Close() // and the keys are gone, however long the program takes to go
	}()
	defer func() {
		if !e.stuck {
			e.thread = <-over // both ways have ended with the program and the connection
		}
	}()

	select {
	case e.program = <-toClient:
	case e.program = <-toProgram:
		if e.program {
			// It no longer reads: what it said last still goes to the client.
			select {
			case <-toClient:
			case <-ctx.Done():
			case <-time.After(drainWithin):
			}
		}
	case <-mute(ctx, asked, answered):
		// The client has said something, and nothing at all came back.
		if ctx.Err() == nil {
			e.program, e.problem = true, saySlow
		}
	}
	e.ran = time.Since(started)
	e.silent = !answered.is()
	_ = conn.Close()
	_ = in.Close()

	// Wait closes the program's output, read to its end or not. When the program ended this it has been read
	// (or has had drainWithin). When the client did, nobody wants the rest; and something the program left
	// behind may hold the output open, so waiting for its end first could be for ever.
	e.reaped = make(chan struct{})
	waited := make(chan error, 1)
	go wait(cmd, waited, e.reaped)
	byItself := closeWithin
	if e.silent && !e.program {
		byItself = max(byItself, firstWithin-e.ran) // the files may still be being copied
	}
	ended := gone(e.reaped, closeWithin)
	if !ended && byItself > closeWithin {
		t := time.NewTimer(byItself - closeWithin)
		select {
		case <-e.reaped:
			ended = true
		case <-t.C:
		case <-ctx.Done(): // turned off: no waiting for that
		}
		t.Stop()
	}
	if ended {
		return e.told(cmd, <-waited, said)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	if !gone(e.reaped, stopWithin) {
		killGroup(cmd)
		if !gone(e.reaped, killWithin) {
			e.stuck = true
			return e
		}
	}
	return e.told(cmd, <-waited, said)
}

// pump copies until src ends or dst takes no more. Unlike io.Copy it leaves nothing behind in its buffer: a
// Thread network's keys go by here.
func pump(dst io.Writer, src io.Reader) error {
	buf := make([]byte, 16<<10)
	defer clear(buf)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			_, werr := dst.Write(buf[:n])
			clear(buf[:n])
			if werr != nil {
				return werr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// mark is a writer that knows whether anything was written, and when that began. What it was is not kept.
type mark struct {
	w     io.Writer
	first atomic.Int64 // when, since began; 0 for not yet
	began time.Time
}

func newMark(w io.Writer) *mark { return &mark{w: w, began: time.Now()} }

func (m *mark) Write(p []byte) (int, error) {
	if m.first.Load() == 0 && len(p) > 0 {
		m.first.Store(int64(max(1, time.Since(m.began))))
	}
	return m.w.Write(p)
}

func (m *mark) is() bool { return m.first.Load() != 0 }

// mute closes what it answers when ctx ends, or when firstWithin has passed since the client first said
// something and the program has not said a thing.
func mute(ctx context.Context, asked, answered *mark) <-chan struct{} {
	out := make(chan struct{})
	go func() {
		defer close(out)
		tick := time.NewTicker(max(firstWithin/40, time.Millisecond))
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			if answered.is() {
				<-ctx.Done()
				return
			}
			if at := asked.first.Load(); at != 0 && time.Since(asked.began)-time.Duration(at) > firstWithin {
				return
			}
		}
	}()
	return out
}

// wait takes the program's end, and whatever it started and left behind with it.
func wait(cmd *exec.Cmd, waited chan<- error, reaped chan<- struct{}) {
	err := cmd.Wait()
	killGroup(cmd) // no such group, as a rule
	waited <- err
	close(reaped)
}

func gone(reaped <-chan struct{}, within time.Duration) bool {
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-reaped:
		return true
	case <-t.C:
		return false
	}
}

// told adds what the program's end says, for a program that ended by itself.
func (e ending) told(cmd *exec.Cmd, err error, said *tail) ending {
	if !e.program {
		return e
	}
	if e.problem == "" {
		e.problem = exitProblem(cmd, said, "")
	}
	if err != nil {
		e.detail = err.Error()
	}
	if s := said.String(); s != "" {
		e.detail = strings.TrimPrefix(e.detail+": "+s, ": ")
	}
	return e
}

// tail keeps the end of what the program says on standard error: enough for why it stopped, and nothing
// is logged while it runs.
type tail struct {
	mu sync.Mutex
	b  []byte
}

const tailMost = 1024

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p[max(0, len(p)-tailMost):]...)
	if over := len(t.b) - tailMost; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

// hexRE is a run of bytes in hex, bare or parted by colons, dashes or spaces: a frame, a key or a radio's
// address, none of which belongs in the log.
var hexRE = regexp.MustCompile(`\b(?:0x)?[0-9A-Fa-f]{2}(?:[:\- ]?[0-9A-Fa-f]{2}){3,}\b`)

// String is the last line, short, with anything that may be from a frame taken out.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := bytes.TrimSpace(t.b)
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	s := hexRE.ReplaceAllString(strings.ToValidUTF8(string(b), "?"), "<hex>")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return s
}
