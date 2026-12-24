//go:build dot

package wifiwatch

import (
	"context"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/snapcast"
)

func TestBroadcastRecoveryWaitsForSnapcast(t *testing.T) {
	var state *esphome.TextSensor
	for _, e := range snapcast.Get().Entities() {
		if s, ok := e.(*esphome.TextSensor); ok && s.ObjectID == "snapcast_state" {
			state = s
		}
	}
	if state == nil {
		t.Fatal("no Snapcast state sensor")
	}
	defer state.Set(state.Get())

	for _, when := range []string{"already playing", "starts during probe"} {
		t.Run(when, func(t *testing.T) {
			bw := newBcWorld()
			b := bw.watch()
			b.held = New().bc.held
			state.Set("connected")
			for range 20 {
				bw.step(b, true)
			}

			if when == "already playing" {
				state.Set("playing")
			} else {
				b.gatewayUp = func(context.Context) bool {
					state.Set("playing")
					return true
				}
			}
			for range int(bcQuiet / every) {
				bw.step(b, false)
			}
			if bw.reassocs != 0 || !b.notTill.IsZero() {
				t.Fatal("reassociated or backed off during playback")
			}

			state.Set("connected")
			b.gatewayUp = func(context.Context) bool { return true }
			bw.step(b, false)
			if bw.reassocs != 1 {
				t.Fatal("did not reassociate on the first idle check")
			}
		})
	}
}
