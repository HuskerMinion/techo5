package media

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A phone's name never reaches the log through a received track's lines: only that it is Bluetooth.
func TestLoggedKeepsAPhonesNameOut(t *testing.T) {
	for item, want := range map[string]string{
		BluetoothPrefix + "Sam's iPhone": "Bluetooth",
		"AirPlay":                        "AirPlay",
		"Video":                          "Video",
	} {
		if got := logged(item); got != want {
			t.Errorf("logged(%q) = %q, want %q", item, got, want)
		}
	}

	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	r := &ranShort{item: BluetoothPrefix + "Sam's iPhone"}
	r.look(1, false, time.Unix(1_000_000, 0))
	r.look(2, false, time.Unix(1_000_001, 0))
	r.done()
	if strings.Contains(buf.String(), "Sam") || !strings.Contains(buf.String(), "item=Bluetooth") {
		t.Fatalf("ran short logged:\n%s", buf.String())
	}
}

// A gap counts only when the track was not held up: a look told the track was held counts nothing.
func TestRanShortSkipsHeldGaps(t *testing.T) {
	r := &ranShort{item: "AirPlay"}
	r.from(0)
	r.look(3, true, time.Unix(1_000_000, 0))
	if r.times != 0 {
		t.Fatalf("held gaps counted: %d", r.times)
	}
	r.look(4, false, time.Unix(1_000_000, 0))
	if r.times != 1 {
		t.Fatalf("times %d, want 1", r.times)
	}
}

// A hold that began and ended within a read is seen after it, though the track was not held before
// the read or after it: what it emptied is not a gap.
func TestAHoldWithinAReadIsSeen(t *testing.T) {
	m := &Stream{}
	held, holds := m.holdState()
	if held || m.heldSince(holds) {
		t.Fatal("held with no hold")
	}
	m.mu.Lock()
	m.block()
	m.unblock()
	m.mu.Unlock()
	if m.held() || !m.heldSince(holds) {
		t.Fatal("a hold that came and went was missed")
	}
	if _, holds = m.holdState(); m.heldSince(holds) {
		t.Fatal("a hold over before the count was taken was counted")
	}
}

// The line for a gap says the longest wait for audio since the line before, and none from a hold.
func TestRanShortSaysTheLongestWait(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	at := time.Unix(1_000_000, 0)
	r := &ranShort{item: "AirPlay"}
	r.waited(640, 3*time.Second)
	r.look(0, true, at)
	r.waited(640, 700*time.Millisecond)
	r.waited(640, 20*time.Millisecond)
	r.look(1, false, at)
	r.waited(640, 40*time.Millisecond)
	r.look(2, false, at.Add(ranShortEvery))
	r.waited(640, 90*time.Millisecond)
	r.look(3, false, at.Add(ranShortEvery+time.Second))
	r.waited(0, receiveQuiet) // the sender stopping: no audio came late
	r.done()
	var got []string
	for _, f := range strings.Fields(buf.String()) {
		if w, ok := strings.CutPrefix(f, "longest_wait_ms="); ok {
			got = append(got, w)
		}
	}
	if want := "700 40 90"; strings.Join(got, " ") != want {
		t.Fatalf("waits logged %v, want %s:\n%s", got, want, buf.String())
	}
}

// The line also says the longest this side took between two reads and the most sound queued, since the
// line before; a hold, during which nothing is read, counts in neither.
func TestRanShortSaysTheBusiestAndTheQueue(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	at := time.Unix(1_000_000, 0)
	r := &ranShort{item: "AirPlay"}
	r.asks(at) // the first read: nothing came before it
	r.read = at
	r.asks(at.Add(5 * time.Second))
	r.queued(900 * time.Millisecond)
	r.look(0, true, at) // held: all of that was on purpose
	r.asks(at.Add(9 * time.Second))
	r.read = at.Add(9 * time.Second)
	r.asks(at.Add(9*time.Second + 30*time.Millisecond))
	r.queued(210 * time.Millisecond)
	r.queued(40 * time.Millisecond)
	r.look(1, false, at)
	r.queued(600 * time.Millisecond)
	r.look(2, false, at.Add(time.Second))
	r.done()
	var got []string
	for _, f := range strings.Fields(buf.String()) {
		for _, k := range []string{"longest_busy_ms=", "most_queued_ms="} {
			if v, ok := strings.CutPrefix(f, k); ok {
				got = append(got, v)
			}
		}
	}
	if want := "30 210 0 600"; strings.Join(got, " ") != want {
		t.Fatalf("logged %v, want %s:\n%s", got, want, buf.String())
	}
}
