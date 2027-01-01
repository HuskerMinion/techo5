package detect

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// A model that names its front end runs on it wherever it came from; one that doesn't keeps the rule
// by where it came from.
func TestFrontEndTag(t *testing.T) {
	zserge := wake.Model{Path: "testdata/frontend-zserge.tflite", FromHomeAssistant: true}
	if exactFor(zserge, false) {
		t.Fatal("a Home Assistant word tagged zserge ran on the exact front end")
	}
	if exactFor(zserge, true) {
		t.Fatal("a word tagged zserge ran on the exact front end with the switch on")
	}
	tflm := wake.Model{Path: "testdata/frontend-tflm.tflite"}
	if !exactFor(tflm, false) {
		t.Fatal("an image word tagged tflm ran on the approximate front end")
	}
	untagged := wake.Model{Path: "testdata/no-such-file.tflite", FromHomeAssistant: true}
	if !exactFor(untagged, false) {
		t.Fatal("an untagged Home Assistant word left the exact front end")
	}
	if exactFor(wake.Model{Path: "testdata/no-such-file.tflite"}, false) {
		t.Fatal("an untagged image word left the approximate front end")
	}
}
