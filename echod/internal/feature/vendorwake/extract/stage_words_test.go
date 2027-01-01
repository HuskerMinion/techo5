package extract

import (
	"slices"
	"testing"
)

// The words test: a word is staged only when asked for, once, from the first language asked that has it,
// else from en-US; every word the source holds is listed.
func TestStageWords(t *testing.T) {
	newFS := func() *stageMemFS {
		fsys := makeValidStageMemFS()
		fsys.addFile("local/models/keyword/en-US/COMPUTER/pryon.manifest", []byte("computer"))
		fsys.addFile("local/models/keyword/en-US/COMPUTER/sub/model.bin", []byte("computer model"))
		fsys.addFile("local/models/keyword/en-US/ECHO/pryon.manifest", []byte("echo en"))
		fsys.addFile("local/models/keyword/de-DE/ALEXA/pryon.manifest", []byte("alexa de"))
		fsys.addFile("local/models/keyword/de-DE/ECHO/pryon.manifest", []byte("echo de"))
		fsys.addFile("local/models/keyword/en-US/STOP/pryon.manifest", []byte("not a word"))
		fsys.addFile("local/models/keyword/en-US/NOMANIFEST/readme", []byte("no manifest"))
		return fsys
	}

	dst := t.TempDir()
	staged, err := Stage(newFS(), dst, []string{"de-DE"}, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if len(staged.Words) != 0 {
		t.Fatalf("words staged without being asked for: %v", staged.Words)
	}
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(staged.Found.Words(), want) || !slices.Equal(staged.Found["ECHO"], []string{"de-DE", "en-US"}) {
		t.Fatalf("Found = %v, want %v", staged.Found, want)
	}
	for _, f := range assertStageTreeCleanModes(t, dst) {
		if f == "local/models/keyword/en-US/ECHO/pryon.manifest" {
			t.Fatal("ECHO staged without being asked for")
		}
	}

	dst = t.TempDir()
	staged, err = StageWords(newFS(), dst, []string{"de-DE"}, []string{"ECHO", "COMPUTER", "AMAZON"}, DefaultStageLimits())
	if err != nil {
		t.Fatalf("StageWords: %v", err)
	}
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(staged.Words, want) {
		t.Fatalf("Words = %v, want %v", staged.Words, want)
	}
	if want := []string{"de-DE", "en-US"}; !slices.Equal(staged.Locales, want) {
		t.Fatalf("Locales = %v, want %v", staged.Locales, want)
	}
	files := assertStageTreeCleanModes(t, dst)
	for _, want := range []string{
		"local/models/keyword/de-DE/ECHO/pryon.manifest",
		"local/models/keyword/en-US/COMPUTER/pryon.manifest",
		"local/models/keyword/en-US/COMPUTER/sub/model.bin",
	} {
		if !slices.Contains(files, want) {
			t.Errorf("%s not staged", want)
		}
	}
	if slices.Contains(files, "local/models/keyword/en-US/ECHO/pryon.manifest") {
		t.Error("ECHO staged twice")
	}

	if _, err := StageWords(newFS(), t.TempDir(), nil, []string{"../ALEXA"}, DefaultStageLimits()); err == nil {
		t.Error("StageWords accepted a word that is not a folder name")
	}
}

// A TWRP backup read in one pass keeps the folders of the words asked for and every word's manifest, so
// the words it holds can be listed and the chosen ones copied.
func TestTWRPKeepsChosenWords(t *testing.T) {
	keep := twrpWant([]string{"COMPUTER"})
	for p, want := range map[string]bool{
		"system/local/models/keyword/en-US/ALEXA/x.onnx":        true,
		"system/local/models/keyword/en-US/COMPUTER/x.onnx":     true,
		"system/local/models/keyword/en-US/ECHO/pryon.manifest": true,
		"system/local/models/keyword/en-US/ECHO/x.onnx":         false,
		"system/local/models/keyword/en-US/STOP/pryon.manifest": false,
		"system/local/models/aligner/a.wa":                      false,
		"system/lib/libpryon.so":                                true,
	} {
		if got := keep(p); got != want {
			t.Errorf("twrpWant(%q) = %v, want %v", p, got, want)
		}
	}
	if twrpWant(nil)("system/local/models/keyword/en-US/COMPUTER/x.onnx") {
		t.Error("a word's models kept with no word asked for")
	}
}
