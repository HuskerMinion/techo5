package setup

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// A browser let in while the page is kept up stays in across a restart, and is out once it is off.
func TestKeptUpPageRemembersBrowsers(t *testing.T) {
	t.Cleanup(func() { _ = config.Set().Security().SetupAlways(false) })
	if err := config.Set().Security().SetupAlways(true); err != nil {
		t.Fatal(err)
	}
	f := build()
	token, ok := f.await()
	if !ok || !f.press() {
		t.Fatal("the browser was not let in")
	}
	f.Close()
	if !f.On() {
		t.Fatal("Close took down a page that is kept up")
	}
	restarted := build()
	if !restarted.letIn(token) || restarted.letIn("somebody else") {
		t.Fatal("after a restart only the remembered browser is in")
	}
	if err := restarted.SetAlways(false); err != nil {
		t.Fatal(err)
	}
	if restarted.On() || restarted.letIn(token) {
		t.Fatal("switched off, the page and the browser must be gone")
	}
}
