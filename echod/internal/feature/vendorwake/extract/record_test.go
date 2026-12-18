package extract

import (
	"reflect"
	"slices"
	"testing"
)

// A recording of every word, written out again for fewer words, is byte for byte the stream a stage of
// just those words writes, for a full copy and for words alone, and keeps the copy's limits.
func TestRecordingReplay(t *testing.T) {
	fsys := makeValidStageMemFS()
	fsys.addFile("local/models/keyword/en-US/COMPUTER/pryon.manifest", []byte("computer"))
	fsys.addFile("local/models/keyword/en-US/COMPUTER/sub/model.bin", []byte("computer model"))
	fsys.addFile("local/models/keyword/en-US/ECHO/pryon.manifest", []byte("echo"))
	fsys.addFile("local/models/keyword/en-US/AMAZON/pryon.manifest", []byte("amazon"))
	fsys.addFile("local/models/keyword/de-DE/ECHO/pryon.manifest", []byte("echo de"))
	fsys.addFile("local/models/keyword/de-DE/ALEXA/pryon.manifest", []byte("alexa de"))
	all := []string{"AMAZON", "COMPUTER", "ECHO", "HEY_DISNEY"}

	// What a sink is handed, in order: the stream the device would be sent.
	stream := func(write func(sink *Recording) (Staged, error)) ([]recorded, Staged) {
		t.Helper()
		sink := &Recording{}
		staged, err := write(sink)
		if err != nil {
			t.Fatal(err)
		}
		return sink.entries, staged
	}

	for _, c := range []struct {
		wordsOnly bool
		locales   []string
	}{{false, nil}, {true, nil}, {false, []string{"de-DE"}}, {true, []string{"de-DE"}}} {
		wordsOnly, locales := c.wordsOnly, c.locales
		stage := StageStreamWords
		if wordsOnly {
			stage = StageStreamWordsOnly
		}
		rec := &Recording{}
		staged, err := stage(fsys, rec, locales, all, DefaultStageLimits())
		if err != nil {
			t.Fatal(err)
		}
		rec.Staged = staged
		if !rec.Holds([]string{"ECHO", "COMPUTER"}) || rec.Holds([]string{"HEY_DISNEY"}) {
			t.Fatalf("Holds wrong for %v", staged.Words)
		}
		for _, words := range [][]string{nil, {"COMPUTER"}, {"ECHO", "AMAZON"}, all} {
			want, wantStaged := stream(func(sw *Recording) (Staged, error) {
				return stage(fsys, sw, locales, words, DefaultStageLimits())
			})
			got, gotStaged := stream(func(sw *Recording) (Staged, error) {
				return rec.Replay(sw, words, DefaultStageLimits())
			})
			if !reflect.DeepEqual(got, want) {
				t.Errorf("wordsOnly %v locales %v words %v: replay differs from a stage", wordsOnly, locales, words)
			}
			if gotStaged.Files != wantStaged.Files || gotStaged.Libs != wantStaged.Libs ||
				gotStaged.ModelFiles != wantStaged.ModelFiles || gotStaged.Bytes != wantStaged.Bytes ||
				!slices.Equal(gotStaged.Words, wantStaged.Words) || !slices.Equal(gotStaged.FoundWords, wantStaged.FoundWords) ||
				!slices.Equal(gotStaged.Locales, wantStaged.Locales) {
				t.Errorf("wordsOnly %v words %v: replay reports %+v, a stage %+v", wordsOnly, words, gotStaged, wantStaged)
			}
		}
		lim := DefaultStageLimits()
		lim.MaxBytes = 10
		if _, err := rec.Replay(&Recording{}, all, lim); err == nil {
			t.Error("replay past the byte limit taken")
		}
	}
}
