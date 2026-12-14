//go:build linux

package vdec

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// The helper refuses --server without --libdir (tools/vdec/main.c), and the libraries are the chroot's
// /lib bind: a launch without it failed every start on the unit while the fake helper here passed.
func TestHelperArgsNameTheLibraryBind(t *testing.T) {
	want := []string{"/techo5-vdec", "--libdir", "/lib", "--server"}
	if strings.Join(helperArgs, " ") != strings.Join(want, " ") {
		t.Fatalf("helperArgs = %q, want %q", helperArgs, want)
	}
	if "/"+filepath.Base(binSource) != helperArgs[0] {
		t.Errorf("the binary is bound as /%s, started as %s", filepath.Base(binSource), helperArgs[0])
	}
}

// The C side's own rule, read from its source, so the two cannot drift apart again unseen.
func TestHelperServerNeedsLibdirInTheCSource(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	src, err := os.ReadFile(filepath.Join(filepath.Dir(here), "../../../../tools/vdec/main.c"))
	if err != nil {
		t.Skip("tools/vdec/main.c not found:", err)
	}
	if !regexp.MustCompile(`if \(server && \(!libdir`).Match(src) {
		t.Fatal("main.c no longer requires --libdir with --server: check helperArgs against it")
	}
	if !bytes.Contains(src, []byte(`"--libdir"`)) || !bytes.Contains(src, []byte(`"--server"`)) {
		t.Fatal("main.c's options changed: check helperArgs against it")
	}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return &out
}

func TestLineLogSplitsAndCuts(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	l.Write([]byte("first li"))
	l.Write([]byte("ne\nsecond\n\npart"))
	if got := strings.Count(out.String(), "vdec helper"); got != 2 {
		t.Fatalf("%d lines logged, want 2 (an unfinished line waits): %s", got, out)
	}
	if !strings.Contains(out.String(), `says="first line"`) || !strings.Contains(out.String(), "says=second") {
		t.Errorf("lines: %s", out)
	}
	out.Reset()
	l.Write(bytes.Repeat([]byte("x"), lineMax*2))
	if strings.Count(out.String(), "vdec helper") != 1 || strings.Contains(out.String(), strings.Repeat("x", lineMax+1)) {
		t.Errorf("a long line is logged once, cut at %d bytes: %d bytes logged", lineMax, out.Len())
	}
}

func TestLineLogIsRateLimited(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for i := range linesPerMinute * 3 {
		fmt.Fprintf(l, "line %d\n", i)
	}
	if got := strings.Count(out.String(), "vdec helper"); got != linesPerMinute {
		t.Fatalf("%d lines logged in a minute, want %d", got, linesPerMinute)
	}
	l.window = l.window.Add(-2 * time.Minute) // the minute is over
	out.Reset()
	l.Write([]byte("later\n"))
	if !strings.Contains(out.String(), "lines left out") || !strings.Contains(out.String(), "count=80") ||
		!strings.Contains(out.String(), "says=later") {
		t.Errorf("after the minute: %s", out)
	}
}

func TestLineLogFlushAndBlankLines(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for range linesPerMinute * 2 {
		l.Write([]byte("\n  \n"))
	}
	l.Write([]byte("real\nno newline"))
	if !strings.Contains(out.String(), "says=real") || strings.Contains(out.String(), "no newline") {
		t.Fatalf("blank lines used the budget, or an unfinished line was logged early: %s", out)
	}
	l.flush()
	if !strings.Contains(out.String(), `says="no newline"`) {
		t.Errorf("flush did not log the last line: %s", out)
	}
	for i := range linesPerMinute + 5 {
		fmt.Fprintf(l, "line %d\n", i)
	}
	out.Reset()
	l.flush()
	if !strings.Contains(out.String(), "lines left out") {
		t.Errorf("flush did not say what was left out: %s", out)
	}
}

// The vendor library warns once per keyframe about some streams: one line, then a count.
func TestLineLogCountsALineSaidAgain(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for range 30 {
		l.Write([]byte("vdec[W/VDO_LOG] [Warning] bDirect8x8InferenceFlag should be 1 (0)\n"))
	}
	if got := strings.Count(out.String(), "bDirect8x8"); got != 1 {
		t.Fatalf("logged %d times before anything else, want 1: %s", got, out)
	}
	l.Write([]byte("something else\n"))
	if !strings.Contains(out.String(), "said again") || !strings.Contains(out.String(), "times=29") ||
		!strings.Contains(out.String(), `says="something else"`) {
		t.Errorf("the repeat count and the next line: %s", out)
	}
	if l.n != 3 { // the line, its count, the next line: 29 repeats are not 29 lines
		t.Errorf("the minute's lines: n=%d, want 3", l.n)
	}
	l.Write([]byte("something else\n"))
	out.Reset()
	l.flush()
	if !strings.Contains(out.String(), "times=1") {
		t.Errorf("flush did not log the count: %s", out)
	}
}

// Pairs of the same line, each pair new, still stay within the minute's lines: the counts are lines too.
func TestLineLogRepeatCountsAreLimited(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for i := range 200 {
		fmt.Fprintf(l, "pair %d\npair %d\n", i, i)
	}
	if got := strings.Count(out.String(), "level=INFO"); got != linesPerMinute {
		t.Fatalf("%d lines logged in a minute, want %d", got, linesPerMinute)
	}
}

// A line left out over the limit is not later said to have come again, and the line logged before it
// is not counted again across it.
func TestLineLogDroppedLineIsNotCounted(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for i := range linesPerMinute {
		fmt.Fprintf(l, "line %d\n", i)
	}
	fmt.Fprintf(l, "dropped\ndropped\n")
	if l.again != 0 || l.last != "" {
		t.Fatalf("after a dropped line said twice: again=%d last=%q, want 0 and none", l.again, l.last)
	}
	fmt.Fprintf(l, "line %d\n", linesPerMinute-1)
	if l.again != 0 {
		t.Fatalf("again=%d after a dropped line, want 0", l.again)
	}
	l.window = l.window.Add(-2 * time.Minute) // the next minute: room again
	out.Reset()
	l.Write([]byte("next\n"))
	l.flush()
	if strings.Contains(out.String(), "said again") || !strings.Contains(out.String(), "count=3") ||
		!strings.Contains(out.String(), "says=next") {
		t.Errorf("after the minute: %s", out)
	}
}

// With one line left in the minute, a new line is logged rather than the count of the one before.
func TestLineLogNewLineBeforeTheCount(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for i := range linesPerMinute - 1 {
		fmt.Fprintf(l, "line %d\n", i)
	}
	fmt.Fprintf(l, "line %d\nline %d\nfatal: it broke\n", linesPerMinute-2, linesPerMinute-2)
	o := out.String()
	if !strings.Contains(o, `says="fatal: it broke"`) || strings.Contains(o, "said again") {
		t.Errorf("the new line lost its place to a count: %s", o)
	}
	if got := strings.Count(o, "level=INFO"); got != linesPerMinute || l.n != linesPerMinute {
		t.Errorf("logged %d lines, n=%d, want %d", got, l.n, linesPerMinute)
	}
	out.Reset()
	l.flush()
	if !strings.Contains(out.String(), `lines left out" count=1`) {
		t.Errorf("the skipped count was not told as left out: %s", out)
	}
	if l.extra != 0 || l.quiet {
		t.Errorf("after flush: extra=%d quiet=%v, want 0 and false", l.extra, l.quiet)
	}
	// The same skip in a minute that then turns over: the warning counts it and the next minute
	// starts clean.
	l = &lineLog{}
	for i := range linesPerMinute - 1 {
		fmt.Fprintf(l, "line %d\n", i)
	}
	fmt.Fprintf(l, "line %d\nline %d\nfatal: it broke\n", linesPerMinute-2, linesPerMinute-2)
	l.window = l.window.Add(-2 * time.Minute)
	out.Reset()
	l.Write([]byte("next\n"))
	if !strings.Contains(out.String(), `lines left out" count=1`) || l.extra != 0 || l.n != 1 {
		t.Errorf("at the minute: extra=%d n=%d: %s", l.extra, l.n, out)
	}
}

// A line seen again in a later minute is logged again, not folded into a count.
func TestLineLogSameLineInALaterMinute(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	l.Write([]byte("decode error\n"))
	l.window = l.window.Add(-3 * time.Hour)
	out.Reset()
	l.Write([]byte("decode error\n"))
	if !strings.Contains(out.String(), `says="decode error"`) || strings.Contains(out.String(), "said again") {
		t.Errorf("hours later: %s", out)
	}
}

// A line repeated for longer than a minute has its count logged when the minute turns over.
func TestLineLogRepeatCountAtTheMinute(t *testing.T) {
	out := captureLog(t)
	l := &lineLog{}
	for range 10 {
		l.Write([]byte("every keyframe\n"))
	}
	l.window = l.window.Add(-2 * time.Minute)
	l.Write([]byte("every keyframe\n"))
	o := out.String()
	var count string
	for _, ln := range strings.Split(o, "\n") {
		if strings.Contains(ln, "times=9") {
			count = ln
		}
	}
	if !strings.Contains(count, `says="every keyframe"`) {
		t.Errorf("the count does not say which line: %q", count)
	}
	if !strings.Contains(o, "times=9") || strings.Index(o, "times=9") > strings.LastIndex(o, `says="every keyframe"`) {
		t.Errorf("the count, then the line with its new time: %s", o)
	}
	if l.n != 2 {
		t.Errorf("n=%d after the minute, want 2 (the count and the line)", l.n)
	}
}

// startLocked returns as soon as the child has started, not when it exits (a send nobody read until then
// once hung every hardware video), with started run before exited, and exited once the child is reaped.
func TestStartLockedReturnsWhileTheChildRuns(t *testing.T) {
	var order []string
	var mu sync.Mutex
	note := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
	done := make(chan struct{})
	cmd := exec.Command("sleep", "2")
	t0 := time.Now()
	if err := startLocked(cmd, func(pid int) {
		if pid <= 0 {
			t.Errorf("pid %d", pid)
		}
		note("started")
	}, func() { note("exited"); close(done) }); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("startLocked took %v: it waited for the child", d)
	}
	_ = cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("exited never ran")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "started" || order[1] != "exited" {
		t.Errorf("order %v", order)
	}
	// A child that cannot start: the error, and neither function.
	if err := startLocked(exec.Command("/nonexistent/helper"), func(int) { t.Error("started ran") }, func() { t.Error("exited ran") }); err == nil {
		t.Error("no error for a missing binary")
	}
}
