package setup

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/upload"
)

// An upload's done message says what it did: a first pass over a file that gives words alone never says
// Amazon's engine is ready.
func TestVendorWakeDoneMessage(t *testing.T) {
	for name, tc := range map[string]struct {
		res   vendorwake.Result
		asked []string
		want  string
	}{
		"the engine copied":                  {vendorwake.Result{Found: true, FoundWords: keywords.Found{"ECHO": {"en-US"}}}, nil, tr("web_vw_done")},
		"words ticked":                       {vendorwake.Result{WordsOnly: true, Words: []string{"ECHO"}}, []string{"ECHO"}, tr("web_vw_words_done")},
		"another file's words to tick":       {vendorwake.Result{WordsOnly: true, FoundWords: keywords.Found{"AMAZON": {"en-US"}, "ECHO": {"en-US"}}, Words: []string{"ECHO"}}, nil, ""},
		"another file with every word here":  {vendorwake.Result{WordsOnly: true, FoundWords: keywords.Found{"ECHO": {"en-US"}}, Words: []string{"ECHO"}}, nil, tr("web_vw_words_done")},
		"another file with no words besides": {vendorwake.Result{WordsOnly: true}, nil, tr("web_vw_pc_none")},
	} {
		if got := vendorWakeDoneMessage(tc.res, tc.asked); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if formatVendorWakeProgress(upload.ProgressEvent{Stage: upload.StageDone}) != "" {
		t.Error("the last progress line claims the engine")
	}
}
