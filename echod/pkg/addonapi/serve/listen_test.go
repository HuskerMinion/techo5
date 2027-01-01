package serve

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An answer may ask for longer listening, within its limits, and only of an add-on given listen.longer;
// the answer stands without it.
func TestAnAnswerAsksForLongerListening(t *testing.T) {
	for _, granted := range []bool{true, false} {
		r := newRig(t, func(dir string) Grant {
			g := everything(dir)
			g.Caps, g.Assistant = append(slices.Clone(g.Caps), addonapi.CapAssistant), []string{"next"}
			g.Caps = slices.DeleteFunc(g.Caps, func(c string) bool { return c == addonapi.CapListenLonger })
			if granted {
				g.Caps = append(g.Caps, addonapi.CapListenLonger)
			}
			return g
		})
		c := r.dial()
		calls := make(chan addonapi.CommandEvent, 4)
		go func() {
			for ev := range c.Events() {
				var ce addonapi.CommandEvent
				if ev.Event == addonapi.EventCommand && ev.Decode(&ce) == nil {
					calls <- ce
				}
			}
		}()
		done := make(chan addonapi.CommandReply, 1)
		go func() {
			a, err := r.s.AssistantAnswer(ctx(t), "meals", "next", nil)
			if err != nil {
				t.Error(err)
			}
			done <- a
		}()
		ce := <-calls
		if !granted {
			if err := c.ReplyCommandListen(ctx(t), ce.Call, "Step 2.", 30); code(err) != addonapi.CodeDenied {
				t.Errorf("without the capability: %v", err)
			}
			if err := c.ReplyCommand(ctx(t), ce.Call, true, "Step 2."); err != nil {
				t.Fatal(err)
			}
			if a := <-done; a.ListenSeconds != 0 || a.Text != "Step 2." {
				t.Errorf("answered %+v", a)
			}
			continue
		}
		for _, n := range []int{-1, addonapi.MaxListenSeconds + 1} {
			if err := c.ReplyCommandListen(ctx(t), ce.Call, "Step 2.", n); code(err) != addonapi.CodeBadRequest {
				t.Errorf("%d seconds: %v", n, err)
			}
		}
		if err := c.ReplyCommandListen(ctx(t), ce.Call, "Step 2.", addonapi.MaxListenSeconds); err != nil {
			t.Fatal(err)
		}
		if a := <-done; a.ListenSeconds != addonapi.MaxListenSeconds || a.Text != "Step 2." {
			t.Errorf("answered %+v", a)
		}
	}
}
