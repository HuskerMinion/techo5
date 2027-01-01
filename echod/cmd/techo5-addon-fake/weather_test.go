package main

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake answers weather.get with a forecast, on a dot too, and tells the add-on when the keyboard
// changes it.
func TestTheFakeTakesWeather(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	c, keys, _, done := fakeWith(t, `"weather.read"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w, err := c.WeatherGet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Available || w.Units != addonapi.UnitsF || w.Current == nil || *w.Current.Temperature != 63 || w.Today == nil || len(w.Hours) != 3 {
		t.Fatalf("weather.get: %+v", w)
	}
	_, _ = io.WriteString(keys, "weather 70\n")
	for {
		select {
		case e := <-c.Events():
			if e.Event != addonapi.EventWeather {
				continue
			}
			var got addonapi.Weather
			if err := e.Decode(&got); err != nil || *got.Current.Temperature != 70 {
				t.Fatalf("weather event: %+v %v", got, err)
			}
		case <-ctx.Done():
			t.Fatal("no weather event")
		}
		break
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
