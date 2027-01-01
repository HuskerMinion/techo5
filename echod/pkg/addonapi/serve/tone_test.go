package serve

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// toneSink records every SetTone call the server makes.
type toneSink struct {
	mu    sync.Mutex
	calls [][]addonapi.ToneFilter
}

func (k *toneSink) SetTone(filters []addonapi.ToneFilter) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls = append(k.calls, slices.Clone(filters))
}

func (k *toneSink) last() []addonapi.ToneFilter {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.calls) == 0 {
		return nil
	}
	return slices.Clone(k.calls[len(k.calls)-1])
}

func (k *toneSink) count() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.calls)
}

// tone.set validates every filter, applies valid lists to the speaker sink, rejects bad requests
// without disturbing active filters, and clears on tone.clear or when the last connection closes
// (#927).
func TestSoundToneSetValidateAndClear(t *testing.T) {
	r := newRig(t, everything)
	sink := &toneSink{}
	r.s.SetTone(sink)
	c := r.dial()

	want := []addonapi.ToneFilter{
		{FreqHz: 120, GainDB: 3.5, Q: 1.2},
		{FreqHz: 3200, GainDB: -2.0, Q: 2.5},
	}
	if err := c.SetTone(ctx(t), want); err != nil {
		t.Fatalf("SetTone: %v", err)
	}
	if got := r.s.ToneOwner(); got != "meals" {
		t.Errorf("ToneOwner = %q, want %q", got, "meals")
	}
	if got := r.s.ToneFilters(); !slices.Equal(got, want) {
		t.Errorf("ToneFilters = %+v, want %+v", got, want)
	}
	if got := sink.last(); !slices.Equal(got, want) {
		t.Errorf("sink = %+v, want %+v", got, want)
	}

	// Bypass client-side checks with raw Call to verify daemon-side validation rejects every bad
	// value without altering the currently active filters.
	badRequests := []struct {
		name string
		args any
		want string
	}{
		{"too many filters", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 60, GainDB: 1, Q: 1},
			{FreqHz: 120, GainDB: 1, Q: 1},
			{FreqHz: 500, GainDB: 1, Q: 1},
			{FreqHz: 2000, GainDB: 1, Q: 1},
			{FreqHz: 8000, GainDB: 1, Q: 1},
			{FreqHz: 12000, GainDB: 1, Q: 1},
		}}, addonapi.CodeTooLarge},
		{"freq below 40", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 1000, GainDB: 1, Q: 1},
			{FreqHz: 30, GainDB: 1, Q: 1},
		}}, addonapi.CodeBadRequest},
		{"freq above 16000", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 18000, GainDB: 1, Q: 1},
		}}, addonapi.CodeBadRequest},
		{"gain out of range", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 1000, GainDB: 6.5, Q: 1},
		}}, addonapi.CodeBadRequest},
		{"gain off 0.5 step", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 1000, GainDB: 1.25, Q: 1},
		}}, addonapi.CodeBadRequest},
		{"q below 0.3", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 1000, GainDB: 1, Q: 0.2},
		}}, addonapi.CodeBadRequest},
		{"q above 8", addonapi.ToneSet{Filters: []addonapi.ToneFilter{
			{FreqHz: 1000, GainDB: 1, Q: 9},
		}}, addonapi.CodeBadRequest},
		{"unknown field", map[string]any{"filters": []any{}, "extra": true}, addonapi.CodeBadRequest},
	}
	before := sink.count()
	for _, tc := range badRequests {
		err := c.Call(ctx(t), addonapi.OpToneSet, tc.args, nil)
		if code(err) != tc.want {
			t.Errorf("%s: err=%v (code %q), want %q", tc.name, err, code(err), tc.want)
		}
	}
	if sink.count() != before {
		t.Errorf("bad tone.set calls reached sink (%d -> %d)", before, sink.count())
	}
	if got := r.s.ToneFilters(); !slices.Equal(got, want) {
		t.Errorf("bad tone.set changed active filters: %+v", got)
	}

	// tone.clear clears filters and releases ownership.
	if err := c.ClearTone(ctx(t)); err != nil {
		t.Fatalf("ClearTone: %v", err)
	}
	if got := r.s.ToneOwner(); got != "" {
		t.Errorf("ToneOwner after clear = %q, want empty", got)
	}
	if got := sink.last(); len(got) != 0 {
		t.Errorf("sink after clear = %+v, want empty", got)
	}

	// Setting filters across two connections keeps them when one closes, and clears them when the
	// last connection closes.
	c2 := r.dial()
	if err := c.SetTone(ctx(t), want); err != nil {
		t.Fatalf("SetTone again: %v", err)
	}
	c.Close()
	if got := r.s.ToneOwner(); got != "meals" {
		t.Errorf("ToneOwner dropped while second connection was still open: %q", got)
	}
	c2.Close()
	eventually(t, "tone cleared on last connection close", func() bool {
		return r.s.ToneOwner() == "" && len(sink.last()) == 0
	})
}

// Only one add-on may hold sound.tone at a time: a second add-on's tone.set is refused with busy
// until the first clears, disconnects, stops, or loses sound.tone (#927).
func TestSoundToneExclusiveHolder(t *testing.T) {
	r := newRig(t, everything)
	sink := &toneSink{}
	r.s.SetTone(sink)

	otherPath, err := r.s.Open(Grant{ID: "eq-two", UID: uint32(os.Getuid()), Caps: []string{addonapi.CapSoundTone}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.s.Close("eq-two") })

	c1 := r.dial()
	c2, err := addonapi.Dial(ctx(t), otherPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2.Close() })

	f1 := []addonapi.ToneFilter{{FreqHz: 200, GainDB: 2.5, Q: 1.0}}
	f2 := []addonapi.ToneFilter{{FreqHz: 4000, GainDB: -3.0, Q: 2.0}}

	if err := c1.SetTone(ctx(t), f1); err != nil {
		t.Fatalf("c1 SetTone: %v", err)
	}

	// Second add-on is refused with CodeBusy and a clear message.
	err = c2.SetTone(ctx(t), f2)
	if code(err) != addonapi.CodeBusy || !strings.Contains(err.Error(), addonapi.CapSoundTone) {
		t.Fatalf("second add-on SetTone: err=%v, want CodeBusy mentioning %s", err, addonapi.CapSoundTone)
	}
	// Second add-on's tone.clear does not clear the first add-on's filters.
	if err := c2.ClearTone(ctx(t)); err != nil {
		t.Fatalf("second add-on ClearTone: %v", err)
	}
	if got := r.s.ToneOwner(); got != "meals" {
		t.Errorf("ToneOwner after second add-on clear = %q, want meals", got)
	}
	if got := sink.last(); !slices.Equal(got, f1) {
		t.Errorf("sink after second add-on clear = %+v, want %+v", got, f1)
	}

	// Stopping the first add-on (Close) clears its filters and lets the second add-on take over.
	r.s.Close("meals")
	if got := r.s.ToneOwner(); got != "" {
		t.Errorf("ToneOwner after Close = %q, want empty", got)
	}
	if got := sink.last(); len(got) != 0 {
		t.Errorf("sink after Close = %+v, want empty", got)
	}
	if err := c2.SetTone(ctx(t), f2); err != nil {
		t.Fatalf("c2 SetTone after c1 stopped: %v", err)
	}
	if got := r.s.ToneOwner(); got != "eq-two" {
		t.Errorf("ToneOwner = %q, want eq-two", got)
	}
	if got := sink.last(); !slices.Equal(got, f2) {
		t.Errorf("sink = %+v, want %+v", got, f2)
	}

	// Reopening eq-two without sound.tone (losing the capability on update) clears its filters and
	// denies further tone.set calls.
	newPath, err := r.s.Open(Grant{ID: "eq-two", UID: uint32(os.Getuid()), Caps: []string{addonapi.CapSound}})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.s.ToneOwner(); got != "" {
		t.Errorf("ToneOwner after losing capability = %q, want empty", got)
	}
	if got := sink.last(); len(got) != 0 {
		t.Errorf("sink after losing capability = %+v, want empty", got)
	}
	c2New, err := addonapi.Dial(ctx(t), newPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2New.Close() })
	if err := c2New.SetTone(ctx(t), f2); code(err) != addonapi.CodeDenied {
		t.Errorf("SetTone without sound.tone: err=%v, want CodeDenied", err)
	}
	if err := c2New.ClearTone(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Errorf("ClearTone without sound.tone: err=%v, want CodeDenied", err)
	}
}

// Without a tone sink wired on the server, tone ops answer unavailable.
func TestSoundToneUnavailableWithoutSink(t *testing.T) {
	r := newRig(t, everything)
	c := r.dial()
	if err := c.SetTone(ctx(t), []addonapi.ToneFilter{{FreqHz: 1000, GainDB: 1, Q: 1}}); code(err) != addonapi.CodeUnavailable {
		t.Errorf("SetTone with no sink: err=%v, want CodeUnavailable", err)
	}
}

// tone.set from a closed connection or when the add-on has no connections is refused, toneDrop
// leaves filters intact if a new connection is already open, and flooding tone.set is rate limited
// with a strike.
func TestSoundToneCloseRaceAndRateLimit(t *testing.T) {
	r := newRig(t, everything)
	r.freeze()
	r.advance(time.Since(r.s.Now()) + time.Hour)
	sink := &toneSink{}
	r.s.SetTone(sink)

	c := r.dial()
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	r.s.mu.Unlock()

	// A stale tone.set from a closed connection must be refused and leave no filters applied.
	gone := make(chan struct{})
	close(gone)
	stale := &conn{s: r.s, a: a, gone: gone}
	rawArgs := json.RawMessage(`{"filters":[{"freq_hz":1000,"gain_db":2,"q":1}]}`)
	if _, err := r.s.toneOp(stale, addonapi.Request{Op: addonapi.OpToneSet, Args: rawArgs}); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("tone.set on closed conn: err=%v, want CodeUnavailable", err)
	}
	if r.s.ToneOwner() != "" || len(r.s.ToneFilters()) != 0 {
		t.Fatalf("stale tone.set applied filters: owner=%q filters=%+v", r.s.ToneOwner(), r.s.ToneFilters())
	}

	// toneDrop called while a connection is still open must NOT clear active filters.
	f := []addonapi.ToneFilter{{FreqHz: 1000, GainDB: 2, Q: 1}}
	if err := c.SetTone(ctx(t), f); err != nil {
		t.Fatalf("SetTone: %v", err)
	}
	r.s.toneDrop(a)
	if r.s.ToneOwner() != "meals" || !slices.Equal(r.s.ToneFilters(), f) {
		t.Fatalf("toneDrop cleared filters while connection was open: owner=%q filters=%+v", r.s.ToneOwner(), r.s.ToneFilters())
	}

	// Flooding tone.set past ToneSetBurst is refused with CodeRateLimited and records a strike.
	r.advance(10 * time.Second)
	for i := range addonapi.ToneSetBurst {
		if err := c.SetTone(ctx(t), f); err != nil {
			t.Fatalf("SetTone #%d within burst: %v", i+1, err)
		}
	}
	if err := c.SetTone(ctx(t), f); code(err) != addonapi.CodeRateLimited {
		t.Fatalf("SetTone past burst: err=%v, want CodeRateLimited", err)
	}
	r.s.mu.Lock()
	strikes := len(a.strikes)
	r.s.mu.Unlock()
	if strikes == 0 {
		t.Error("rate-limited tone.set did not record a strike")
	}
}
