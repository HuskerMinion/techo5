package extract

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A file made for another Echo TECHO5 knows passes for its words only; an unknown device, a file whose
// update metadata names another device than its build.prop, or an update naming none does not.
func TestCheckBoardWords(t *testing.T) {
	for _, tc := range []struct {
		name      string
		info      SourceInfo
		wordsOnly bool
		wantErr   error
	}{
		{"own board", SourceInfo{Device: "biscuit"}, false, nil},
		{"own update", SourceInfo{Kind: SourcePayloadZip, Device: "cannoli", OTADevice: "cannoli"}, false, nil},
		{"a Show's backup", SourceInfo{Device: "athena"}, true, nil},
		{"a Show's update", SourceInfo{Kind: SourceBlockOTA, Device: "checkers", OTADevice: "checkers"}, true, nil},
		{"unknown device", SourceInfo{Device: "pixel"}, false, ErrWrongBoard},
		{"update naming no target", SourceInfo{Kind: SourceFileZip, Device: "athena"}, false, ErrFormat},
		{"metadata for another device", SourceInfo{Kind: SourcePayloadZip, Device: "athena", OTADevice: "cronos"}, false, ErrWrongBoard},
		{"own build.prop, another target", SourceInfo{Kind: SourcePayloadZip, Device: "biscuit", OTADevice: "athena"}, false, ErrWrongBoard},
		{"no device", SourceInfo{}, false, ErrFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CheckBoardWords(tc.info, "biscuit")
			if tc.name == "own update" {
				got, err = CheckBoardWords(tc.info, "cannoli")
			}
			if got != tc.wordsOnly || (tc.wantErr == nil) != (err == nil) || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("CheckBoardWords = %v, %v; want %v, %v", got, err, tc.wordsOnly, tc.wantErr)
			}
		})
	}
}

// A words-only stage takes only the words asked for: no build.prop, engine, linker, or the file's Alexa.
func TestStageWordsOnly(t *testing.T) {
	fsys := makeValidStageMemFS()
	fsys.addFile("local/models/keyword/en-US/COMPUTER/pryon.manifest", []byte("computer"))
	fsys.addFile("local/models/keyword/en-US/AMAZON/pryon.manifest", []byte("amazon"))
	fsys.addFile("local/models/keyword/de-DE/ALEXA/pryon.manifest", []byte("alexa de"))
	dst := t.TempDir()
	staged, err := StageWordsOnly(fsys, dst, []string{"de-DE"}, []string{"COMPUTER", "ALEXA"}, DefaultStageLimits())
	if err != nil {
		t.Fatalf("StageWordsOnly: %v", err)
	}
	if !slices.Equal(staged.Words, []string{"COMPUTER"}) || !slices.Equal(staged.FoundWords, []string{"AMAZON", "COMPUTER"}) {
		t.Fatalf("Words %v FoundWords %v", staged.Words, staged.FoundWords)
	}
	files := assertStageTreeCleanModes(t, dst)
	for _, f := range files {
		if !strings.HasPrefix(f, "local/models/keyword/en-US/COMPUTER/") {
			t.Errorf("staged %s", f)
		}
	}
	if len(files) == 0 {
		t.Fatal("nothing staged")
	}
	// The list pass on a file holding no other words stages nothing and finds nothing.
	staged, err = StageWordsOnly(makeValidStageMemFS(), t.TempDir(), nil, nil, DefaultStageLimits())
	if err != nil || len(staged.Words) != 0 || len(staged.FoundWords) != 0 {
		t.Fatalf("empty: %+v %v", staged, err)
	}
}
