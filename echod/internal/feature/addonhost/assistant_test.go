package addonhost

import (
	"context"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The assistant is given the commands the owner agreed to, of an add-on that is connected, and only while
// what they send out is what was agreed to.
func TestAssistantCommands(t *testing.T) {
	r := newHostRig(t)
	r.g.Name = "Meals"
	r.g.Man.Capabilities = append(r.g.Man.Capabilities, addonapi.CapAssistant)
	r.g.Man.Assistant = &addonapi.Assistant{Commands: []addonapi.AssistantCommand{
		{Name: "next", Description: "Reads the next step."}, {Name: "step", Description: "Reads a step."}}, Sends: "Sends nothing"}
	r.g.Agreed.Sends, r.g.Agreed.Assistant = "Sends nothing", []string{"step"}
	if got := assistantCommands(r.g); len(got) != 0 {
		t.Errorf("given %v without the capability agreed to", got)
	}
	r.g.Agreed.Capabilities = r.g.Man.Capabilities
	path, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.h.AssistantCommands(); len(got) != 0 {
		t.Errorf("given %v of an add-on that is not connected", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	got := r.h.AssistantCommands()
	if len(got) != 1 || got[0].ID != "meals" || got[0].Addon != "Meals" || got[0].Name != "step" ||
		got[0].Description != "Reads a step." || !got[0].Args["to"].Required {
		t.Errorf("given %+v", got)
	}
	if _, err := r.h.Assistant(ctx, "meals", "next", nil); addonapi.CodeOf(err) != addonapi.CodeDenied {
		t.Errorf("a command not agreed to: %v", err)
	}
	r.mu.Lock()
	r.g.Agreed.Sends = "Sends pictures"
	r.mu.Unlock()
	if got := r.h.AssistantCommands(); len(got) != 0 {
		t.Errorf("given %v with other words agreed to", got)
	}
}
