//go:build !dot

package display

import (
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/alarm"
)

// What changes an alarm while a tap on its switch waits to be saved is kept: a new time stays, one that
// turned itself off as it rang stays off, and one deleted stays gone.
func TestTheAlarmSwitchKeepsAChangeMadeMeanwhile(t *testing.T) {
	once := config.Alarm{ID: "once", Hour: 7, Days: config.DaysOnce, On: true}
	off, later := once, once
	off.On = false
	later.Hour, later.On = 8, false

	for _, c := range []struct {
		name   string
		change func(*config.Alarm)
		want   []config.Alarm
	}{
		{"new time", func(a *config.Alarm) { a.Hour = 8 }, []config.Alarm{later}},
		{"rang", func(a *config.Alarm) { a.On = false }, []config.Alarm{off}},
		{"deleted", func(*config.Alarm) {
			if err := config.Set().Alarms().Delete(once.ID); err != nil {
				t.Error(err)
			}
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			useConfig(t, filepath.Join(t.TempDir(), "state.json"))
			if err := config.Set().Alarms().Put(once); err != nil {
				t.Fatal(err)
			}
			d := &Display{poke: make(chan struct{}, 1)}
			done := make(chan bool, 1)
			// Update holds the alarms' lock while it runs this, so the tap has read the alarm and waits.
			if err := alarm.Get().Update(once.ID, func(a *config.Alarm) {
				go func() { done <- d.alarmRowTap("alarm:"+once.ID, partMain, -1) }()
				if !waitsForALock("(*Display).alarmRowTap(") {
					t.Error("the tap never waited for the alarms' lock")
				}
				c.change(a)
			}); err != nil {
				t.Fatal(err)
			}
			if !<-done {
				t.Error("the row was not taken as an alarm's")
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
