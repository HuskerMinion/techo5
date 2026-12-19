package extract

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"testing"
)

// The setup page's reader lists a file by recording a stage at a far larger limit, which keeps every
// regional variant of Alexa. Copying from that recording over the real limit leaves out the least
// preferred variants that do not fit, as a stage at that limit does (#866), from the recording: reading
// the file again cost a Spanish copy of an Echo Show 8's 1.1 GB update a second full read of it, minutes
// on a slower computer with nothing sent to the device meanwhile (#1066).
func TestReplayDropsRegionalVariantsOverTheLimit(t *testing.T) {
	fsys := makeValidStageMemFS()
	big := bytes.Repeat([]byte{7}, 4096)
	for _, loc := range []string{"es-ES", "es-US", "es-MX"} {
		fsys.addFile("local/models/keyword/"+loc+"/ALEXA/pryon.manifest", []byte(loc+" manifest"))
		fsys.addFile("local/models/keyword/"+loc+"/ALEXA/sub/int8_streaming.onnx", big)
	}
	fsys.addFile("local/models/keyword/es-ES/AMAZON/pryon.manifest", []byte("amazon es"))
	fsys.addFile("local/models/keyword/es-ES/AMAZON/int8_streaming.onnx", big[:1000])
	locales := []string{"es-ES", "es-US", "es-MX"}
	roomy := DefaultStageLimits()
	roomy.MaxBytes *= 5
	rec := &Recording{}
	staged, err := StageStreamWords(fsys, rec, locales, []string{"AMAZON"}, roomy)
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	rec.Staged = staged

	for _, c := range []struct {
		name    string
		words   []string
		over    int64 // bytes over the limit with every variant
		dropped []string
	}{
		{"every variant fits", nil, 0, nil},
		{"one variant left out", nil, 1, []string{"es-MX"}},
		{"both left out", nil, 4200, []string{"es-MX", "es-US"}},
		{"with a word", []string{"AMAZON"}, 1, []string{"es-MX"}},
	} {
		all, err := rec.Replay(&Recording{}, c.words, roomy)
		if err != nil {
			t.Fatal(err)
		}
		lim := DefaultStageLimits()
		lim.MaxBytes = all.Bytes - c.over

		want := &Recording{}
		wantStaged, err := StageStreamWords(fsys, want, locales, c.words, lim)
		if err != nil {
			t.Fatalf("%s: stage at the limit: %v", c.name, err)
		}
		got := &Recording{}
		restaged := false
		gotStaged, err := ReplayOrStage(rec, got, c.words, lim, func() (Staged, error) { restaged = true; return Staged{}, nil })
		if err != nil || restaged {
			t.Fatalf("%s: ReplayOrStage: err %v, read the file again %v", c.name, err, restaged)
		}
		if !reflect.DeepEqual(got.entries, want.entries) {
			t.Errorf("%s: the replay differs from a stage at the limit:\n got %v\nwant %v", c.name, rels(got.entries), rels(want.entries))
		}
		if !slices.Equal(gotStaged.Dropped, c.dropped) || !slices.Equal(gotStaged.Dropped, wantStaged.Dropped) ||
			!slices.Equal(gotStaged.Locales, wantStaged.Locales) || gotStaged.Bytes != wantStaged.Bytes ||
			gotStaged.Files != wantStaged.Files || gotStaged.ModelFiles != wantStaged.ModelFiles ||
			!slices.Equal(gotStaged.Words, wantStaged.Words) {
			t.Errorf("%s: replay reports %+v, a stage %+v", c.name, gotStaged, wantStaged)
		}
		if gotStaged.Bytes > lim.MaxBytes {
			t.Errorf("%s: wrote %d bytes past the %d limit", c.name, gotStaged.Bytes, lim.MaxBytes)
		}
	}

	// What must go (the engine, Alexa in en-US and in Spanish, the words) over the limit is refused
	// before anything is written, as a stage at the limit refuses it, without the file read again: a
	// Spanish copy with more words than fit was told so only after a second full read (#1066).
	lim := DefaultStageLimits()
	lim.MaxBytes = 4096
	if _, err := StageStreamWords(fsys, &Recording{}, locales, nil, lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("stage with the core over the limit: %v, want ErrLimit", err)
	}
	out := &Recording{}
	if _, err := rec.Replay(out, nil, lim); !errors.Is(err, ErrLimit) || len(out.entries) != 0 {
		t.Fatalf("Replay with the core over the limit: %v, %d entries written; want ErrLimit and none", err, len(out.entries))
	}
	restaged := false
	if _, err := ReplayOrStage(rec, out, nil, lim, func() (Staged, error) { restaged = true; return Staged{}, nil }); !errors.Is(err, ErrLimit) || restaged {
		t.Fatalf("core over the limit: err %v, read the file again %v; want ErrLimit, not read again", err, restaged)
	}

	// Over another limit (one the recording itself was made within), the file is staged again.
	lim = roomy
	lim.MaxModelFiles = 1
	restaged = false
	if _, err := ReplayOrStage(rec, &Recording{}, nil, lim, func() (Staged, error) { restaged = true; return Staged{}, nil }); err != nil || !restaged {
		t.Fatalf("over the model file limit: err %v, staged again %v", err, restaged)
	}
}

func rels(es []recorded) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.rel
	}
	return out
}
