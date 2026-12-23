package main

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake answers calendar.get with upcoming events, on a dot too, and tells the add-on when the
// keyboard changes it.
func TestTheFakeTakesCalendar(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	c, keys, _, done := fakeWith(t, `"calendar.read"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cal, err := c.CalendarGet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !cal.Available || cal.Until == "" || len(cal.Events) != 2 || cal.Events[0].Title != "Dentist" || !cal.Events[1].AllDay {
		t.Fatalf("calendar.get: %+v", cal)
	}
	_, _ = io.WriteString(keys, "calendar Lunch\n")
	for {
		select {
		case e := <-c.Events():
			if e.Event != addonapi.EventCalendar {
				continue
			}
			var got addonapi.Calendar
			if err := e.Decode(&got); err != nil || !got.Available || len(got.Events) != 2 || got.Events[0].Title != "Lunch" {
				t.Fatalf("calendar event: %+v %v", got, err)
			}
		case <-ctx.Done():
			t.Fatal("no calendar event")
		}
		break
	}
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
