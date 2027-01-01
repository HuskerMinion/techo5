package zigbee

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

// program is a stand-in for techo5-rcp: check and run are shell, and $DIR a folder of the test's own.
func program(t *testing.T, check, run string) (path, dir string) {
	t.Helper()
	dir = t.TempDir()
	path = filepath.Join(dir, "techo5-rcp")
	script := "#!/bin/sh\nDIR='" + dir + "'\ncase $1 in\ncheck)\n" + check + "\n;;\nrun)\n" + run + "\n;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, dir
}

// echoes answers every byte with itself, and notes its process id.
const echoes = "echo $$ >> $DIR/pids\nexec cat"

func quickTimes(t *testing.T) {
	t.Helper()
	was := []time.Duration{stopWithin, killWithin, quickly, firstWait, closeWithin, firstWithin}
	stopWithin, killWithin, quickly, firstWait = 300*time.Millisecond, 2*time.Second, 0, 0
	closeWithin = 300 * time.Millisecond
	t.Cleanup(func() {
		stopWithin, killWithin, quickly, firstWait, closeWithin, firstWithin = was[0], was[1], was[2], was[3], was[4], was[5]
	})
}

// serving is a server on loopback that lets in everyone, until the test changes it.
func serving(t *testing.T, path string, change func(*server)) (*server, string, context.CancelFunc) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(path)
	s.allowed = func(netip.Addr) bool { return true }
	if change != nil {
		change(s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.serve(ctx, ln); err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the server did not stop")
		}
	}
	t.Cleanup(stop)
	return s, ln.Addr().String(), stop
}

func dial(t *testing.T, addr, from string) net.Conn {
	t.Helper()
	d := net.Dialer{Timeout: 5 * time.Second}
	if from != "" {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(from)}
	}
	c, err := d.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	return c
}

// has is whether c has the radio: what it sends comes back.
func has(t *testing.T, c net.Conn, say string) {
	t.Helper()
	if _, err := io.WriteString(c, say); err != nil {
		t.Fatalf("sending %q: %v", say, err)
	}
	got := make([]byte, len(say))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != say {
		t.Fatalf("sent %q, got %q, %v", say, got, err)
	}
}

// closed is whether c was closed with nothing said on it.
func closed(t *testing.T, c net.Conn) {
	t.Helper()
	b, err := io.ReadAll(c)
	var ne net.Error
	if len(b) != 0 || errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("the connection was not closed at once: %d bytes, %v", len(b), err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1000 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func pids(dir string) []int {
	b, _ := os.ReadFile(filepath.Join(dir, "pids"))
	var out []int
	for _, f := range strings.Fields(string(b)) {
		n, _ := strconv.Atoi(f)
		out = append(out, n)
	}
	return out
}

func running(pid int) bool { return syscall.Kill(pid, 0) == nil }

// Every byte value, in runs of every size, comes through both ways as it went in.
func TestBytesGoThroughUnchanged(t *testing.T) {
	quickTimes(t)
	path, _ := program(t, "", echoes)
	_, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	sent := make([]byte, 3<<20)
	r := rand.New(rand.NewSource(1))
	r.Read(sent)
	go func() {
		for b := sent; len(b) > 0; {
			n := min(len(b), 1+r.Intn(70000))
			if _, err := c.Write(b[:n]); err != nil {
				return
			}
			b = b[n:]
		}
	}()
	got := make([]byte, len(sent))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, sent) {
		t.Fatal("what came back is not what was sent")
	}
}

// Home Assistant's border router asks the radio for its time as soon as it is up, and Amazon's program ends
// itself on that. This one does too, on the bytes as they come. The client is to get an answer and keep the radio.
func TestAskingForTheTimeDoesNotEndTheProgram(t *testing.T) {
	const asEnv = "TECHO5_TEST_RADIO"
	if os.Getenv(asEnv) != "" {
		var f []byte
		for b := make([]byte, 1); ; {
			if _, err := os.Stdin.Read(b); err != nil {
				os.Exit(0)
			}
			if f = append(f, b[0]); b[0] != 0x7e {
				continue
			}
			if bytes.HasPrefix(f[min(1, len(f)):], []byte{2, 0x82, 0x10}) {
				os.Exit(255)
			}
			_, _ = os.Stdout.Write(f)
			f = nil
		}
	}
	quickTimes(t)
	path, _ := program(t, "", asEnv+"=1 exec '"+os.Args[0]+"' -test.run='^"+t.Name()+"$'")
	s, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	has(t, c, "~hello~")
	if _, err := io.WriteString(c, "\x83\x02\x82\x10\x00\x00\x00\x00\x00\x00\x00\x00\xfe\xe7~"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "~\x83\x06\x82\x10" {
		t.Fatalf("got % x, %v", got, err)
	}
	for b := got[:1]; ; { // the rest of it
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		if b[0] == '~' {
			break
		}
	}
	has(t, c, "still there~")
	if busy, problem := s.status(); !busy || problem != "" {
		t.Errorf("busy %v, problem %q", busy, problem)
	}
}

// An address that may not connect is closed at once and starts nothing, nor does one from away.
func TestOnlyAllowedAddressesGetIn(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "", echoes)
	var away atomic.Bool
	_, addr, _ := serving(t, path, func(s *server) {
		s.allowed = func(ip netip.Addr) bool { return ip == netip.MustParseAddr("127.0.0.1") }
		s.away = func(string, string) bool { return away.Load() }
	})
	for range 5 {
		closed(t, dial(t, addr, "127.0.0.2"))
	}
	away.Store(true)
	closed(t, dial(t, addr, "127.0.0.1"))
	away.Store(false)
	if n := len(pids(dir)); n != 0 {
		t.Fatalf("the program was started %d times for connections that were refused", n)
	}
	c := dial(t, addr, "127.0.0.1")
	has(t, c, "hello")
	// Nor does a refused one disturb the client that has the radio.
	closed(t, dial(t, addr, "127.0.0.2"))
	has(t, c, "still here")
}

// Who is allowed: Home Assistant's address while it is connected and for the grace after, and the one more
// address, whatever form a connection has it in.
func TestAllowed(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(hapeers.Default.Forget)
	if err := config.Set().Zigbee().Address("2001:db8::9"); err != nil {
		t.Fatal(err)
	}
	left := hapeers.Default.Joined(&net.TCPAddr{IP: net.ParseIP("198.51.100.7"), Port: 4000})
	from := func(ip string) bool { return allowed(hapeers.Of(&net.TCPAddr{IP: net.ParseIP(ip), Port: 5000})) }
	for ip, want := range map[string]bool{
		"198.51.100.7": true, "::ffff:198.51.100.7": true, "2001:db8::9": true,
		"198.51.100.8": false, "2001:db8::7": false, "127.0.0.1": false, "::1": false,
	} {
		if from(ip) != want {
			t.Errorf("%s allowed: %v, want %v", ip, !want, want)
		}
	}
	left()
	if !from("198.51.100.7") {
		t.Error("Home Assistant restarting lost it the radio at once")
	}
	hapeers.Default.Forget()
	if from("198.51.100.7") || !from("2001:db8::9") {
		t.Error("a key thrown away: Home Assistant's address must go, the named one stay")
	}
	if err := config.Set().Zigbee().Address(""); err != nil {
		t.Fatal(err)
	}
	if allowed(netip.Addr{}) || from("2001:db8::9") {
		t.Error("with no address given, no address is allowed")
	}
}

// While a client is there, a second one is closed, from the same address or another, and the first goes on.
func TestOneClientAtATime(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "", echoes)
	_, addr, _ := serving(t, path, nil)
	first := dial(t, addr, "127.0.0.1")
	has(t, first, "one")
	for _, from := range []string{"127.0.0.1", "127.0.0.2"} {
		began := time.Now()
		closed(t, dial(t, addr, from))
		if took := time.Since(began); took > aliveWithin {
			t.Errorf("a client from %s was refused only after %v", from, took)
		}
		has(t, first, "still one")
	}
	if n := len(pids(dir)); n != 1 {
		t.Errorf("the program was started %d times", n)
	}
	first.Close()
	has(t, dial(t, addr, ""), "two") // at once: it waits for the first one's end
}

// A client whose machine no longer answers loses the radio to the next one, and its program is stopped
// before another is started.
func TestADeadClientDoesNotKeepTheRadio(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "", echoes)
	_, addr, _ := serving(t, path, func(s *server) {
		s.alive = func(context.Context, *net.TCPConn) bool { return false }
	})
	dead := dial(t, addr, "127.0.0.1")
	has(t, dead, "one")
	for i, from := range []string{"127.0.0.1", "127.0.0.2"} {
		next := dial(t, addr, from)
		has(t, next, "two")
		closed(t, dead)
		ps := pids(dir)
		if len(ps) != i+2 || running(ps[i]) {
			t.Fatalf("programs %v; the dead client's still running: %v", ps, running(ps[i]))
		}
		dead = next
	}
}

// Only one client waits; a third is closed while the second does.
func TestOneWaits(t *testing.T) {
	quickTimes(t)
	path, _ := program(t, "", echoes)
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	_, addr, _ := serving(t, path, func(s *server) {
		s.alive = func(context.Context, *net.TCPConn) bool { asked <- struct{}{}; <-answer; return false }
	})
	has(t, dial(t, addr, ""), "one")
	second := dial(t, addr, "")
	<-asked
	closed(t, dial(t, addr, ""))
	close(answer)
	has(t, second, "two")
}

// The kernel is asked, on a real connection: one whose machine is there answers within a second or two, and
// one that is closed is not there. (One that vanished cannot be made without a network to cut.)
func TestAliveAsksTheKernel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c := dial(t, ln.Addr().String(), "")
	s, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	tc := s.(*net.TCPConn)
	if err := watch(tc); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond) // idle, so what is heard is the answer to the question
	if !alive(context.Background(), tc) {
		t.Error("a live client was taken for a dead one")
	}
	c.Close()
	if alive(context.Background(), tc) {
		t.Error("a client that hung up was taken for a live one")
	}
	tc.Close()
	if alive(context.Background(), tc) {
		t.Error("a closed connection was taken for a live one")
	}
}

// Its input closed, a program is given the time to end by itself, and is sent nothing.
func TestAClosedInputIsEnough(t *testing.T) {
	quickTimes(t)
	closeWithin = 10 * time.Second
	path, dir := program(t, "", `trap 'echo term >> $DIR/said' TERM
echo up
cat > /dev/null
sleep 0.3
echo ended >> $DIR/said`)
	_, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	if _, err := io.ReadFull(c, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	eventually(t, "the program's end", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "said"))
		return len(b) > 0
	})
	if b, _ := os.ReadFile(filepath.Join(dir, "said")); string(b) != "ended\n" {
		t.Errorf("it said %q", b)
	}
}

// The first run ever copies files before it says a thing: a client that gives up on it, and one that comes
// back, do not have the copy stopped. Turning the radio off does.
func TestTheFirstRunIsLeftToFinish(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "", `[ -e $DIR/copied ] && exec cat
echo $$ >> $DIR/pids
sleep 1.5
echo x > $DIR/copied`)
	_, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	eventually(t, "the program", func() bool { return len(pids(dir)) == 1 })
	c.Close()
	time.Sleep(50 * time.Millisecond)
	has(t, dial(t, addr, ""), "back again")
	if n := len(pids(dir)); n != 1 {
		t.Errorf("the copy was begun %d times", n)
	}

	path, dir = program(t, "", "echo $$ >> $DIR/pids\nexec sleep 300")
	_, addr, stop := serving(t, path, nil)
	dial(t, addr, "").Close()
	eventually(t, "the program", func() bool { return len(pids(dir)) == 1 })
	began := time.Now()
	stop()
	if took := time.Since(began); took > 5*time.Second || running(pids(dir)[0]) {
		t.Errorf("turned off, it took %v; running %v", took, running(pids(dir)[0]))
	}
}

// A program that never says a thing to a client that has is ended, and said; one nobody has said anything
// to is not.
func TestAProgramThatSaysNothing(t *testing.T) {
	quickTimes(t)
	firstWithin = 400 * time.Millisecond
	path, dir := program(t, "", "echo $$ >> $DIR/pids\ncat > /dev/null")
	s, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	eventually(t, "the program", func() bool { return len(pids(dir)) == 1 })
	time.Sleep(2 * firstWithin)
	if busy, p := s.status(); !busy || p != "" {
		t.Fatalf("nothing asked: busy %v, %q", busy, p)
	}
	if _, err := io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	closed(t, c)
	eventually(t, "what is wrong", func() bool { _, p := s.status(); return p == saySlow })
}

// What techo5-rcp says before it gives up is what is shown, for the codes that come with a sentence.
func TestTheProgramsOwnSentence(t *testing.T) {
	quickTimes(t)
	for run, want := range map[string]string{
		"echo 'techo5-rcp: the radio is in use' >&2; exit 5":            "The radio is in use.",
		"echo first >&2; echo 'techo5-rcp: it may be full' >&2; exit 1": "It may be full.",
		"exit 5":                                  sayInUse,
		"echo 'techo5-rcp: ' >&2; exit 3":         sayMissing,
		"echo 'techo5-rcp: usage' >&2; exit 2":    sayCheck,
		"echo 'something of its own' >&2; exit 1": sayCheck,
	} {
		path, _ := program(t, run, "")
		if got, _ := check(context.Background(), path); got != want {
			t.Errorf("%s: said %q, want %q", run, got, want)
		}
	}
	path, _ := program(t, "echo \"techo5-rcp: $(printf '%0400d' 0 | tr 0 z)\" >&2; exit 4", "")
	if got, _ := check(context.Background(), path); len(got) > 255 {
		t.Errorf("%d bytes for a state", len(got))
	}
}

// Asked to stop, with its input closed, before it is killed.
func TestStopAsksFirst(t *testing.T) {
	quickTimes(t)
	stopWithin = 10 * time.Second
	path, dir := program(t, "", `trap 'cat > /dev/null; echo term, input closed >> $DIR/said; exit 0' TERM
echo $$ >> $DIR/pids
echo up
while :; do sleep 0.05; done`)
	_, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	if _, err := io.ReadFull(c, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	eventually(t, "the program saying it was asked", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "said"))
		return string(b) == "term, input closed\n"
	})
	eventually(t, "the program gone", func() bool { return !running(pids(dir)[0]) })
}

// One that will not stop is killed, with what it started.
func TestStopKillsWhatWillNot(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "", `trap '' TERM
sleep 300 &
echo $$ $! >> $DIR/pids
echo up
while :; do sleep 0.05; done`)
	_, addr, _ := serving(t, path, nil)
	c := dial(t, addr, "")
	if _, err := io.ReadFull(c, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	c.Close()
	eventually(t, "the program killed", func() bool { return !running(pids(dir)[0]) })
	if took := time.Since(began); took < stopWithin {
		t.Errorf("killed after %v, before the %v it has to stop", took, stopWithin)
	}
	// Its child is init's to take away once it is dead: a zombie still counts as there.
	eventually(t, "what it started killed", func() bool {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pids(dir)[1]) + "/stat")
		return err != nil || strings.Contains(string(b), ") Z ")
	})
}

// A program that ends takes the connection with it, after the last it said has gone out; one that ends at
// once is not started again for whoever asks until a while has passed, and its exit code says what is wrong.
func TestAProgramThatStops(t *testing.T) {
	quickTimes(t)
	quickly, firstWait = time.Minute, 700*time.Millisecond
	path, dir := program(t, "", "echo $$ >> $DIR/pids\nprintf 'last words'\nexit 4")
	s, addr, _ := serving(t, path, nil)
	if b, _ := io.ReadAll(dial(t, addr, "")); string(b) != "last words" {
		t.Fatalf("the client got %q", b)
	}
	eventually(t, "what is wrong", func() bool { _, p := s.status(); return p == sayDriver })
	for range 5 {
		closed(t, dial(t, addr, ""))
	}
	if n := len(pids(dir)); n != 1 {
		t.Fatalf("started %d times without a pause", n)
	}
	time.Sleep(firstWait)
	if b, _ := io.ReadAll(dial(t, addr, "")); string(b) != "last words" {
		t.Fatalf("after the pause the client got %q", b)
	}
	eventually(t, "a longer pause", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.quick == 2 && time.Until(s.until) > firstWait
	})
	s.forgive()
	if _, p := s.status(); p != "" {
		t.Errorf("turned off and on, still %q", p)
	}
}

// The pause grows to mostWait and no further, however often the program stops.
func TestThePauseIsBounded(t *testing.T) {
	s := newServer("")
	for range 100 {
		s.now = &session{done: make(chan struct{})}
		s.ended(s.now, ending{program: true, ran: time.Millisecond})
		if left := time.Until(s.until); left <= 0 || left > mostWait {
			t.Fatalf("after %d: %v", s.quick, left)
		}
	}
	if left := time.Until(s.until); left < mostWait-time.Second {
		t.Errorf("after 100 the pause is %v", left)
	}
	s.now = &session{done: make(chan struct{})}
	s.ended(s.now, ending{ran: time.Hour})
	if s.quick != 0 {
		t.Error("a good run did not clear the count")
	}
}

// A program that cannot be killed is said, and nobody is served until it is gone.
func TestAStuckProgram(t *testing.T) {
	quickTimes(t)
	path, _ := program(t, "", echoes)
	s, addr, _ := serving(t, path, nil)
	reaped := make(chan struct{})
	s.ended(&session{done: make(chan struct{})}, ending{stuck: true, reaped: reaped})
	if _, p := s.status(); p != sayStuck {
		t.Fatalf("status %q", p)
	}
	closed(t, dial(t, addr, ""))
	close(reaped)
	eventually(t, "clear again", func() bool { _, p := s.status(); return p == "" })
	has(t, dial(t, addr, ""), "again")
}

// A program that takes nothing in does not hold up the end of a turn, with a client that never stops sending.
func TestAProgramThatDoesNotRead(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "", "echo $$ >> $DIR/pids\necho up\nexec sleep 300")
	_, addr, stop := serving(t, path, nil)
	c := dial(t, addr, "")
	if _, err := io.ReadFull(c, make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	go func() {
		for b := make([]byte, 64<<10); ; {
			if _, err := c.Write(b); err != nil {
				return
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	began := time.Now()
	stop()
	if took := time.Since(began); took > 5*time.Second || running(pids(dir)[0]) {
		t.Errorf("the end took %v; the program running: %v", took, running(pids(dir)[0]))
	}
}

// feature is a Feature with settings of its own, running, its port on loopback.
func feature(t *testing.T, path string) (f *Feature, addr func() string) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	var mu sync.Mutex
	at := ""
	f = build(path, func() (net.Listener, error) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			mu.Lock()
			at = ln.Addr().String()
			mu.Unlock()
		}
		return ln, err
	})
	f.srv.allowed = func(netip.Addr) bool { return true }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = f.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return f, func() string { mu.Lock(); defer mu.Unlock(); return at }
}

// opened is the port once it is open: the state says what the radio waits for a moment before that.
func opened(t *testing.T, addr func() string) string {
	t.Helper()
	eventually(t, "the port open", func() bool { return addr() != "" })
	return addr()
}

func (f *Feature) shows(t *testing.T, want string) {
	t.Helper()
	eventually(t, "the state "+want, func() bool { return f.state.Get() == want })
}

// Off is the default, and off nothing listens and nothing is run. On serves; off again closes the
// connection, the program and the port.
func TestTheSwitch(t *testing.T) {
	quickTimes(t)
	path, dir := program(t, "echo x >> $DIR/checks", echoes)
	f, addr := feature(t, path)
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "checks")); err == nil || addr() != "" || f.state.Get() != stateOff {
		t.Fatalf("off: checked %v, listening %q, state %q", err == nil, addr(), f.state.Get())
	}
	f.on.OnCommand(true)
	f.shows(t, stateWaiting)
	c := dial(t, opened(t, addr), "")
	has(t, c, "hello")
	f.shows(t, stateInUse)
	f.on.OnCommand(true) // said twice: nothing changes
	has(t, c, "still here")

	f.on.OnCommand(false)
	closed(t, c)
	f.shows(t, stateOff)
	if running(pids(dir)[0]) {
		t.Error("the program is still running")
	}
	if c, err := net.Dial("tcp", addr()); err == nil {
		c.Close()
		t.Error("the port is still open")
	}
	if config.Get().Zigbee.On {
		t.Error("off was not saved")
	}
}

// A unit without what the radio needs says so, opens no port, and tries again only when asked.
func TestCheckSaysWhatIsWrong(t *testing.T) {
	quickTimes(t)
	for check, want := range map[string]string{
		"echo no files >&2; exit 3": sayMissing, "exit 4": sayDriver, "exit 1": sayCheck,
	} {
		path, dir := program(t, "echo x >> $DIR/checks\n[ -e $DIR/fixed ] && exit 0\n"+check, echoes)
		f, addr := feature(t, path)
		f.on.OnCommand(true)
		f.shows(t, want)
		if addr() != "" {
			t.Errorf("%s: the port was opened", check)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "checks")); string(b) != "x\n" {
			t.Errorf("%s: checked %q", check, b)
		}
		if err := os.WriteFile(filepath.Join(dir, "fixed"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		f.on.OnCommand(true)
		f.shows(t, stateWaiting)
	}
	f, _ := feature(t, filepath.Join(t.TempDir(), "nothing"))
	f.on.OnCommand(true)
	f.shows(t, sayNoProgram)
}

// A check that hangs is given up on, and one that hangs while the radio is turned off holds nothing up.
func TestACheckThatHangs(t *testing.T) {
	quickTimes(t)
	was := checkWithin
	defer func() { checkWithin = was }()
	path, _ := program(t, "trap '' TERM\nwhile :; do sleep 0.05; done", echoes)
	checkWithin = 200 * time.Millisecond
	if p, _ := check(context.Background(), path); p != saySlow {
		t.Errorf("said %q", p)
	}
	checkWithin = time.Minute
	f, _ := feature(t, path)
	f.on.OnCommand(true)
	f.shows(t, stateChecking)
	f.on.OnCommand(false)
	f.shows(t, stateOff)
}

// A client let in by an address that is no longer allowed is let go.
func TestAnAddressTakenAway(t *testing.T) {
	quickTimes(t)
	path, _ := program(t, "", echoes)
	f, addr := feature(t, path)
	f.srv.allowed = allowed
	t.Cleanup(hapeers.Default.Forget)
	left := hapeers.Default.Joined(&net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	defer left()
	f.on.OnCommand(true)
	f.shows(t, stateWaiting)
	c := dial(t, opened(t, addr), "")
	has(t, c, "hello")
	if err := f.SetAddress("198.51.100.9"); err != nil {
		t.Fatal(err)
	}
	has(t, c, "still Home Assistant")
	hapeers.Default.Forget()
	closed(t, c)
	if err := f.SetAddress("a name"); err == nil {
		t.Error("a name was taken for an address")
	}
}

// Nothing that went over the connection, and nothing in hex the program said, is in the log; and the log
// is not filled by whoever knocks.
func TestTheLog(t *testing.T) {
	quickTimes(t)
	quickly = time.Minute
	var mu sync.Mutex
	var buf bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(was)
	path, _ := program(t, "", `head -c 6; echo 'frame 7e8106003601a4 from 00:11:22:33:44:55:66:77 failed' >&2; exit 1`)
	s, addr, stop := serving(t, path, func(s *server) {
		s.allowed = func(ip netip.Addr) bool { return ip == netip.MustParseAddr("127.0.0.1") }
	})
	c := dial(t, addr, "127.0.0.1")
	has(t, c, "SECRET")
	closed(t, c)
	eventually(t, "the end", func() bool { _, p := s.status(); return p != "" })
	for range 50 {
		closed(t, dial(t, addr, "127.0.0.2"))
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	got := buf.String()
	for _, no := range []string{"SECRET", "7e81", "00:11"} {
		if strings.Contains(got, no) {
			t.Errorf("the log has %q:\n%s", no, got)
		}
	}
	if !strings.Contains(got, "frame <hex> from <hex> failed") {
		t.Errorf("why the program stopped is not in the log:\n%s", got)
	}
	if n := strings.Count(got, "a connection was refused"); n != 3 {
		t.Errorf("%d refusals logged, want 3", n)
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
