package streaming

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func captureWarn(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// shairport-sync and nqptp say a warning as "warning: ..." at their default verbosity, and with their
// elapsed and relative times and "file.c:line" ahead of it when verbose (utilities/debug.c's
// generate_preliminary_string). The same message with other numbers in it is the same line.
func TestKeyOfTakesTheNumbersOut(t *testing.T) {
	for _, pair := range [][2]string{
		{"warning: Audio receiver -- Unknown RTP packet of type 0x54 length 12.",
			"warning: Audio receiver -- Unknown RTP packet of type 0x55 length 1024."},
		{"        12.345678901         0.000123456 \"rtp.c:294\" *warning: Audio receiver -- Unknown RTP packet of type 0x54 length 12.",
			"        13.000000001         0.655321000 \"rtp.c:294\" *warning: Audio receiver -- Unknown RTP packet of type 0x54 length 12."},
		{"warning: Cannot select a suitable priority for pinging clock 1c57dcfffe123456 at 198.51.100.7.",
			"warning: Cannot select a suitable priority for pinging clock 1c57dcfffe123499 at 198.51.100.8."},
	} {
		if a, b := keyOf(pair[0]), keyOf(pair[1]); a != b {
			t.Errorf("keys differ:\n%q\n%q", a, b)
		}
	}
	if keyOf("warning: Bad packet on the control port.") == keyOf("warning: Missing or empty packet on the control port.") {
		t.Error("two messages share a key")
	}
}

// A program whose every line is new (a flaky network, a LAN host sending rubbish) puts no more than
// keptPerMinute of them in the log in a minute, then one line saying how many it held back.
func TestKeptLinesHaveABudget(t *testing.T) {
	buf := captureWarn(t)
	l := &logLines{name: "nqptp", keep: airplayWorthLogging}
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for i := range 60 {
		line := fmt.Sprintf("warning: Unrecognised string on the control port: %s", strings.Repeat("x", i+1))
		l.log(line, at.Add(time.Duration(i)*time.Second/2))
	}
	if n := strings.Count(buf.String(), "program says"); n != keptPerMinute {
		t.Fatalf("%d lines in half a minute, want %d:\n%s", n, keptPerMinute, buf.String())
	}
	l.log("warning: Bad packet on the control port.", at.Add(time.Minute+time.Second))
	if !strings.Contains(buf.String(), "lines_suppressed=40") {
		t.Fatalf("no count of what was held back:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "Bad packet") {
		t.Fatal("the next minute's line was not logged")
	}
}

// The count of what was held back goes in the log with the program's next line once the minute is out,
// though that line is not one the log keeps.
func TestTheHeldBackCountDoesNotWaitForAKeptLine(t *testing.T) {
	buf := captureWarn(t)
	l := &logLines{name: "nqptp", keep: airplayWorthLogging}
	l.minute, l.logged, l.suppressed = time.Now().Add(-2*time.Minute), keptPerMinute, 7
	if airplayWorthLogging("nqptp is running") {
		t.Fatal("the test's line is one the log keeps")
	}
	_, _ = l.Write([]byte("nqptp is running\n"))
	if !strings.Contains(buf.String(), "lines_suppressed=7") {
		t.Fatalf("no count after the minute:\n%s", buf.String())
	}
	if !l.minute.IsZero() || l.logged != 0 || l.suppressed != 0 {
		t.Fatalf("the budget did not start over: %v %d %d", l.minute, l.logged, l.suppressed)
	}
}

// nqptp names a sender's PTP clock by its EUI-64, its MAC with fffe in the middle: it does not reach the
// log. The address is left to the bundle's redactor, which knows those.
func TestKeptLinesLoseClockIDs(t *testing.T) {
	buf := captureWarn(t)
	l := &logLines{name: "nqptp", keep: airplayWorthLogging}
	l.log("warning: Cannot select a suitable priority for pinging clock 1C57DCFFFE123456 at 198.51.100.7.", time.Now())
	l.log("warning: Cannot select a suitable priority for second ping of clock 0x1c57dc123456 at 198.51.100.7.", time.Now())
	out := buf.String()
	if strings.Contains(strings.ToLower(out), "1c57dc") || strings.Count(out, "<id>") != 2 {
		t.Fatalf("a clock id reached the log:\n%s", out)
	}
	if scrubIDs("the deadbeefcafe word") != "the deadbeefcafe word" {
		t.Error("a word of letters alone was taken out")
	}
}

// An id printed without its leading zeros is shorter than 16 digits, and goes all the same.
func TestShortClockIDsGo(t *testing.T) {
	if got := scrubIDs("clock 2c57dcfffe1234 here"); strings.Contains(got, "2c57dc") {
		t.Fatalf("a 14 digit id got out: %s", got)
	}
}
