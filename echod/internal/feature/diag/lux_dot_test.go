//go:build dot

package diag

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
)

// The Dot follows its light from the sensor's file: a change goes at once, the next a luxEvery later,
// and once two have gone close together the one after waits luxBusy, each at the first look (luxPoll) then.
//
// In a synctest bubble, with the device's own times: the clock there moves only when the loop waits, so
// a busy machine does not put the readings further apart.
func TestTheDotFollowsItsLight(t *testing.T) {
	file := filepath.Join(t.TempDir(), "illuminance0_input")
	synctest.Test(t, func(t *testing.T) {
		d := &Diag{lux: &esphome.Sensor{}, luxPath: file}
		light := func(v string) {
			t.Helper()
			if err := os.WriteFile(file, []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		// after is the sensor's value once d has gone by and the loop has done what it does then.
		after := func(wait time.Duration, want float32) {
			t.Helper()
			time.Sleep(wait)
			synctest.Wait()
			if got := d.lux.Get(); got != want {
				t.Fatalf("lux %v, want %v", got, want)
			}
		}
		looks := func(d time.Duration) time.Duration { return (d + luxPoll - 1) / luxPoll * luxPoll }
		light("100")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go d.followLux(ctx)

		after(luxPoll, 100)
		light("300")
		after(looks(luxEvery)-time.Millisecond, 100)
		after(time.Millisecond, 300)
		// Two readings have gone close together: a third change waits luxBusy.
		light("900")
		after(looks(luxBusy)-time.Millisecond, 300)
		after(time.Millisecond, 900)
	})
}
