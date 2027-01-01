package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The fake's Home Assistant: a state typed at the keyboard reaches the add-on that reads it, ha.get
// answers it, calls are logged and kept, and with actions off they are refused as a device's are.
func TestTheFakeSimulatesHomeAssistant(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	dir, err := os.MkdirTemp("", "afake")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"lights","version":"0.1.0","command":["lights"],"ports":[],"root":false,
	 "memory_mb":10,"api":1,"capabilities":["ha.read","ha.call"],"ha_read":["light.example","weather.example:temperature"],
	 "ha_call":["light.turn_on"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- run(man, "", filepath.Join(dir, "run"), "show", nil, in, out, drawing{}) }()
	waitFor(t, out, "export TECHO5_ADDON_API=")
	path := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	_, _ = io.WriteString(keys, "ha light.example on\n")
	_, _ = io.WriteString(keys, "ha light.other on\n")
	waitFor(t, out, "the add-on does not read light.other")
	select {
	case ev := <-c.Events():
		if st, ok := addonapi.HAStateOf(ev); !ok || st.Entity != "light.example" || st.State != "on" {
			t.Errorf("event %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("no ha.state")
	}
	if st, err := c.HAGet(ctx, "light.example", ""); err != nil || st.State != "on" {
		t.Errorf("ha.get %+v %v", st, err)
	}
	if st, err := c.HAGet(ctx, "weather.example", "temperature"); err != nil || st.Known {
		t.Errorf("ha.get of one not sent yet %+v %v", st, err)
	}
	if err := c.HACall(ctx, "light.turn_on", []string{"light.example"}, map[string]any{"brightness_pct": 40}); err != nil {
		t.Errorf("ha.call: %v", err)
	}
	waitFor(t, out, "asks Home Assistant to run light.turn_on on light.example brightness_pct=40")
	_, _ = io.WriteString(keys, "actions off\n")
	waitFor(t, out, "does not let the device perform actions")
	if err := c.HACall(ctx, "light.turn_on", []string{"light.example"}, nil); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Errorf("ha.call with actions off: %v", err)
	}
	if err := c.HACall(ctx, "light.turn_off", []string{"light.example"}, nil); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("an action not listed: %v", err)
	}
	_, _ = io.WriteString(keys, "calls\n")
	waitFor(t, out, "asked Home Assistant to run 2 actions")
	_, _ = io.WriteString(keys, "quit\n")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
