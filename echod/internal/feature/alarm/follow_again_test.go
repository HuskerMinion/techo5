package alarm

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// alarms_follow reconnects for a change, not for the list it has (#1500), and a list that could not be
// saved is a change the next time.
func TestFollowingTheSameHelpersDoesNotReconnect(t *testing.T) {
	dir := t.TempDir()
	config.Use(filepath.Join(dir, "state.json"))
	a := &Alarms{}
	var follow *esphome.Action
	for _, x := range a.Actions() {
		if x.Name == "alarms_follow" {
			follow = x
		}
	}
	if follow == nil {
		t.Fatal("no alarms_follow")
	}
	var asked atomic.Int32
	t.Cleanup(component.Reconnect.Listen(func(struct{}) { asked.Add(1) }))
	run := func(list string) (int32, error) {
		call, err := esphome.NewCall(map[string]any{"entities": list})
		if err != nil {
			t.Fatal(err)
		}
		before := asked.Load()
		_, err = follow.Run(call)
		return asked.Load() - before, err
	}
	for _, c := range []struct {
		list string
		want int32
	}{{"input_datetime.a, input_datetime.b", 1}, {"input_datetime.a,input_datetime.b", 0}, {"", 1}, {"", 0}} {
		if n, err := run(c.list); n != c.want || err != nil {
			t.Errorf("%q: %d reconnects (%v), want %d", c.list, n, err, c.want)
		}
	}
	if os.Geteuid() == 0 {
		return // root writes to any folder
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_ = os.Chmod(dir, 0o500)
	if n, err := run("input_datetime.c"); n != 0 || err == nil {
		t.Errorf("not saved: %d reconnects, error %v", n, err)
	}
	_ = os.Chmod(dir, 0o700)
	if n, err := run("input_datetime.c"); n != 1 || err != nil {
		t.Errorf("again: %d reconnects (%v), want 1", n, err)
	}
}
