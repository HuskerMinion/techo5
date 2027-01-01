package setup

import (
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
)

// What changes an alarm while its Turn off waits to be saved is kept: a new time stays, one that turned
// itself off as it rang stays off, and one deleted stays gone.
func TestTurningAnAlarmOffKeepsAChangeMadeMeanwhile(t *testing.T) {
	once := config.Alarm{ID: "once", Hour: 7, Days: config.DaysOnce, On: true}
	off, later := once, once
	off.On = false
	later.Hour, later.On = 8, false

	for _, c := range []struct {
		name   string
		change func(*config.Alarm)
		want   []config.Alarm
		fails  bool
	}{
		{"new time", func(a *config.Alarm) { a.Hour = 8 }, []config.Alarm{later}, false},
		{"rang", func(a *config.Alarm) { a.On = false }, []config.Alarm{off}, false},
		{"deleted", func(*config.Alarm) {
			if err := config.Set().Alarms().Delete(once.ID); err != nil {
				t.Error(err)
			}
		}, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			if err := config.Set().Alarms().Put(once); err != nil {
				t.Fatal(err)
			}
			done := make(chan string, 1)
			// Update holds the alarms' lock while it runs this, so the form has read the alarm and waits.
			if err := alarm.Get().Update(once.ID, func(a *config.Alarm) {
				go func() {
					done <- editFromPage(form(url.Values{"id": {once.ID}, "act": {"toggle"}, "turn": {"off"}}))
				}()
				if !waitsForALock("setup.editFromPage(") {
					t.Error("the form never waited for the alarms' lock")
				}
				c.change(a)
			}); err != nil {
				t.Fatal(err)
			}
			if p := <-done; (p != "") != c.fails {
				t.Errorf("the page said %q, want a problem: %v", p, c.fails)
			}
			if got := config.Get().Alarms.List; len(got) != len(c.want) || len(got) > 0 && !reflect.DeepEqual(got, c.want) {
				t.Errorf("the alarms are %+v, want %+v", got, c.want)
			}
		})
	}
}

// waitsForALock waits for a goroutine that has fn on its stack to wait for a mutex.
func waitsForALock(fn string) bool {
	buf := make([]byte, 1<<20)
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, "[sync.Mutex.Lock") && strings.Contains(g, fn) {
				return true
			}
		}
	}
	return false
}

// The button does what it said when the page was opened: Turn off on a one-off that has rung since, and is
// off already, does not turn it on for the next day.
func TestTheAlarmButtonDoesWhatItSays(t *testing.T) {
	for _, on := range []bool{true, false} {
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		al := config.Alarm{ID: "once", Hour: 7, Days: config.DaysOnce, On: on}
		w := httptest.NewRecorder()
		alarmDrawer(w, "tok", al, nil)
		turn := "off"
		if !on {
			turn = "on"
		}
		if !strings.Contains(w.Body.String(), `name="turn" value="`+turn+`"`) {
			t.Errorf("the form of an alarm with On %v does not send turn=%s", on, turn)
		}

		// Changed since the page was opened, then pressed; and pressed as it was.
		for _, now := range []bool{!on, on} {
			al.On = now
			if err := config.Set().Alarms().Put(al); err != nil {
				t.Fatal(err)
			}
			if p := editFromPage(form(url.Values{"id": {al.ID}, "act": {"toggle"}, "turn": {turn}})); p != "" {
				t.Fatal(p)
			}
			if got := config.Get().Alarms.List[0].On; got != !on {
				t.Errorf("turn=%s on an alarm with On %v left On %v", turn, now, got)
			}
		}
	}
}
