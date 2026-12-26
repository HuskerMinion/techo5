package detect

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// echoBackend scores every word at the first sample of the frame, in hundredths.
type echoBackend struct{ ids map[string]bool }

func (b *echoBackend) load(m wake.Model) error { b.ids[m.ID] = true; return nil }
func (b *echoBackend) unload(id string)        { delete(b.ids, id) }
func (b *echoBackend) failed() []string        { return nil }
func (b *echoBackend) close()                  {}
func (b *echoBackend) feed(f []int16) (map[string]float64, bool) {
	out := map[string]float64{}
	for id := range b.ids {
		out[id] = float64(f[0]) / 100
	}
	return out, true
}

func trialEngine(t *testing.T, mode mic.CommandTrial) (*Engine, *[]*echoBackend, chan int) {
	t.Helper()
	was := build
	var made []*echoBackend
	build = func(wake.Kind) (backend, error) {
		b := &echoBackend{ids: map[string]bool{}}
		made = append(made, b)
		return b, nil
	}
	t.Cleanup(func() { build = was })
	e := New(StopSlot+1, nil)
	e.second = newSecond(mode)
	fired := make(chan int, 4)
	e.OnDetect = func(n int) { fired <- n }
	if err := e.Use(0, wake.Model{ID: "alexa", Kind: wake.KindMicroWakeWord}); err != nil {
		t.Fatal(err)
	}
	return e, &made, fired
}

func TestSecondStreamWakesOnlyWhereItActs(t *testing.T) {
	was := framesLost
	framesLost = func(*mic.Source) uint64 { return 0 }
	t.Cleanup(func() { framesLost = was })
	for mode, want := range map[mic.CommandTrial]bool{mic.TrialShadow: false, mic.TrialEither: true} {
		e, _, _ := trialEngine(t, mode)
		e.scoreBoth([]int16{10}, []int16{99}, nil)
		e.mu.Lock()
		if e.slots[0].holding != want {
			t.Errorf("%s: a word on the command stream alone fired: %v", mode, e.slots[0].holding)
		}
		if u := e.second.seen[0]; u == nil || u.by() != "command" {
			t.Errorf("%s: not noted for the log: %+v", mode, u)
		}
		e.mu.Unlock()
	}
}

func TestSecondStreamKeepsToTheSlots(t *testing.T) {
	was := framesLost
	framesLost = func(*mic.Source) uint64 { return 0 }
	t.Cleanup(func() { framesLost = was })
	e, made, _ := trialEngine(t, mic.TrialEither)
	if err := e.Use(StopSlot, wake.Model{ID: "stop", Kind: wake.KindMicroWakeWord}); err != nil {
		t.Fatal(err)
	}
	e.scoreBoth([]int16{0}, []int16{99}, nil)
	if e.slots[StopSlot].holding {
		t.Error("the stop word fired on the command stream")
	}
	if len(*made) != 2 || (*made)[1].ids["stop"] || !(*made)[1].ids["alexa"] {
		t.Fatalf("the second engine holds %+v", *made)
	}
	if err := e.Use(0, wake.Model{ID: "hey_jarvis", Kind: wake.KindMicroWakeWord}); err != nil {
		t.Fatal(err)
	}
	e.scoreBoth([]int16{0}, []int16{0}, nil)
	if ids := (*made)[1].ids; ids["alexa"] || !ids["hey_jarvis"] {
		t.Fatalf("after changing the word it holds %v", ids)
	}
	e.Quiet(true)
	if e.second.b != nil {
		t.Error("the second engine stayed up with the microphones cut")
	}
	e.Quiet(false)
	e.scoreBoth([]int16{0}, []int16{0}, nil)
	if e.second.b == nil {
		t.Error("the second engine did not come back")
	}
}
