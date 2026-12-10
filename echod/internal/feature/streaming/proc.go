package streaming

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// Restarting: soon after a program that ran a while stops, then backing off to a minute for one that
// keeps stopping at once (a bad stream makes shairport-sync give up, for one).
var (
	restartFirst = 2 * time.Second
	restartMost  = time.Minute
	ranLong      = 30 * time.Second
)

// program is one of the programs this runs: what to run, where its standard output goes (nil for
// nowhere), what is added to the daemon's environment (less the owner's authority) for it, and who it runs as (nil for root).
// What it logs goes to the daemon's log, a line at a time, under name, and only the lines keep says
// are worth keeping (nil keeps every one).
type program struct {
	name   string
	path   string
	args   []string
	stdout io.Writer
	env    []string
	cred   *syscall.Credential
	keep   func(line string) bool
	// see, when set, is shown each kept line as it arrives (with its time), even if the log's own
	// repeat window holds the line back.
	see func(line string, now time.Time)

	// started, when set, is told each time the program is about to start, the first time and again.
	started func()
}

// supervise runs p until ctx ends, starting it again whenever it stops.
func supervise(ctx context.Context, p program) { superviseTries(ctx, p, 0) }

// superviseTries is supervise, but gives up once p has stopped soon after starting (within ranLong) tries
// times in a row, and says whether it did; with tries 0 it never does.
func superviseTries(ctx context.Context, p program, tries int) (gaveUp bool) {
	wait := restartFirst
	quick := 0
	for ctx.Err() == nil {
		if p.started != nil {
			p.started()
		}
		start := time.Now()
		err := runProgram(ctx, p)
		if ctx.Err() != nil {
			return false
		}
		slog.Warn("streaming: a program stopped", "program", p.name, "after", time.Since(start).Round(time.Second), "err", err)
		if time.Since(start) > ranLong {
			wait, quick = restartFirst, 0
		} else {
			wait, quick = min(wait*2, restartMost), quick+1
		}
		if tries > 0 && quick >= tries {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
	return false
}

// runProgram runs p once, until it stops or ctx ends. Asked to stop, it gets a moment to say goodbye
// on the network before it is killed.
func runProgram(ctx context.Context, p program) error {
	cmd := exec.CommandContext(ctx, p.path, p.args...)
	cmd.Stdout = p.stdout
	// The daemon's environment less a certificate authority of the owner's own (lib/ownca): these take in
	// what any phone on the network sends, and what they reach out to (Spotify's servers) is vouched for
	// by the public roots alone, as it is for add-ons.
	cmd.Env = append(ownca.Environ(), p.env...)
	if p.cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: p.cred}
	}
	cmd.Stderr = &logLines{name: p.name, keep: p.keep, see: p.see}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	return cmd.Run()
}

// receiverUser is who the receivers run as: they take in what any phone on the network sends, and
// need no more than a socket (the kernel gives one only to the inet group) and their pipes.
const receiverUser = "streaming"

// receiverCred is the receivers' user, or nil, with a warning, on an image that has not got one: then
// they run as root, as they did before the image made it.
func receiverCred() *syscall.Credential {
	u, err := user.Lookup(receiverUser)
	if err != nil {
		slog.Warn("streaming: no user for the receivers in this image; they run as root", "user", receiverUser, "err", err)
		return nil
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil || uid == 0 {
		slog.Warn("streaming: the receivers' user is not one to run as; they run as root", "user", receiverUser)
		return nil
	}
	c := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	if g, err := user.LookupGroup("inet"); err == nil {
		if id, err := strconv.ParseUint(g.Gid, 10, 32); err == nil {
			c.Groups = []uint32{uint32(id)}
		}
	}
	if c.Groups == nil {
		slog.Warn("streaming: no inet group in this image; the receivers may be refused a network socket")
	}
	return c
}

// handTo makes path the receivers' user's, where they run as one: path alone, never what is under it,
// which that user could have made links of to anything root owns.
func handTo(cred *syscall.Credential, path string) {
	if cred == nil {
		return
	}
	_ = os.Lchown(path, int(cred.Uid), int(cred.Gid))
}

// logLines is a program's standard error, in the daemon's log a line at a time, the last ones kept
// short: these programs say a lot, and only what goes wrong is worth the space.
type logLines struct {
	name string
	keep func(string) bool
	see  func(string, time.Time)
	part []byte
	seen map[string]time.Time // when each kept line, as keyOf has it, was last logged

	// The budget: kept lines logged in the minute from minute, and those held back for it since.
	minute     time.Time
	logged     int
	suppressed int
}

// keptEvery is how often the same kept line is logged again: librespot unable to play skips to the
// next track and fails again, many times a second.
const keptEvery = 30 * time.Second

// keptPerMinute is the most kept lines a program puts in the log in a minute, whatever they say: a flaky
// network, or a host on the LAN sending the receivers rubbish, can make every line a new one, and a line a
// second is some 13 MB of log a day on flash. What goes over is counted, and said once the minute is out.
const keptPerMinute = 20

func (l *logLines) Write(p []byte) (int, error) {
	l.part = append(l.part, p...)
	for {
		i := indexByte(l.part, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(l.part[:i]), "\r")
		l.part = l.part[i+1:]
		if line == "" {
			continue
		}
		now := time.Now()
		if l.keep == nil || l.keep(line) {
			l.log(line, now)
		} else {
			l.roll(now)
		}
	}
	if len(l.part) > 4096 {
		l.part = l.part[:0]
	}
	return len(p), nil
}

// log puts a line in the daemon's log. A program that filters what it says (librespot, shairport-sync,
// nqptp) is left with its warnings and errors, which go in at Warn, where the log a user sends shows
// them: each line once in keptEvery, its time stamps, source line and other numbers aside (keyOf), and
// no more than keptPerMinute of them a minute. Everything else is Debug.
func (l *logLines) log(line string, now time.Time) {
	if l.see != nil {
		l.see(line, now)
	}
	if l.keep == nil {
		slog.Debug("streaming: program says", "program", l.name, "line", clip(line, 300))
		return
	}
	l.roll(now)
	key := keyOf(line)
	if at, ok := l.seen[key]; ok && now.Sub(at) < keptEvery {
		return
	}
	if l.seen == nil || len(l.seen) > 64 {
		l.seen = map[string]time.Time{}
	}
	l.seen[key] = now
	if l.minute.IsZero() {
		l.minute = now
	}
	if l.logged >= keptPerMinute {
		l.suppressed++
		return
	}
	l.logged++
	slog.Warn("streaming: program says", "program", l.name, "line", clip(scrubIDs(line), 300))
}

// roll ends the budget's minute once it is out, saying how many kept lines it held back: at the
// program's next line of any kind, a repeat or one not kept too, so the count does not wait for the next
// line that is logged.
func (l *logLines) roll(now time.Time) {
	if l.minute.IsZero() || now.Sub(l.minute) < time.Minute {
		return
	}
	if l.suppressed > 0 {
		slog.Warn("streaming: program said more than the log keeps", "program", l.name,
			"lines_suppressed", l.suppressed)
	}
	l.minute, l.logged, l.suppressed = time.Time{}, 0, 0
}

var (
	// stampRE is what a program puts ahead of what it says: librespot's "[time LEVEL module] ", and
	// shairport-sync's and nqptp's elapsed and relative times and "file.c:123" when run verbose.
	stampRE = regexp.MustCompile(`^(?:\[[^\]]*\]\s*|\s*-?[0-9]+\.[0-9]+|\s*"[^"]*:[0-9]+")+\s*`)
	// digitsRE is any run of digits: a sequence number, a count, a time, a connection number.
	digitsRE = regexp.MustCompile(`[0-9]+`)
	// idRE is a bare word of 12 to 16 hex digits (an id printed without its leading zeros is shorter): nqptp names a PTP clock by its EUI-64, which is a sender's
	// MAC address with fffe in the middle, and a 12 digit one is a MAC itself. The bundle's redactor knows
	// a MAC only with its colons.
	idRE = regexp.MustCompile(`\b(?:0x)?[0-9A-Fa-f]{12,16}\b`)
)

// keyOf is what tells kept lines apart: the line without what it starts with (stampRE), and with every
// run of digits the same, so the same message with another number in it is the same line.
func keyOf(line string) string {
	return digitsRE.ReplaceAllString(stampRE.ReplaceAllString(line, ""), "#")
}

// scrubIDs takes the hardware ids out of a kept line (idRE): a word of hex digits with at least one
// digit in it, so a long word of the letters a to f alone is left.
func scrubIDs(line string) string {
	return idRE.ReplaceAllStringFunc(line, func(w string) string {
		if !strings.ContainsAny(w, "0123456789") {
			return w
		}
		return "<id>"
	})
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
