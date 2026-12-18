package extract

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

// The setup page's reader lists a file by recording a stage at a far larger limit, which keeps every
// regional variant of Alexa; copying from that recording over the real limit stages the file again,
// leaving out the least preferred variants, rather than failing (#866, release review on 41b6078c3).
func TestReplayOrStageDropsRegionalVariantsOverTheLimit(t *testing.T) {
	fsys := makeValidStageMemFS()
	big := bytes.Repeat([]byte{7}, 4096)
	for _, loc := range []string{"es-ES", "es-US", "es-MX"} {
		fsys.addFile("local/models/keyword/"+loc+"/ALEXA/pryon.manifest", []byte(loc+" manifest"))
		fsys.addFile("local/models/keyword/"+loc+"/ALEXA/int8_streaming.onnx", big)
	}
	locales := []string{"es-ES", "es-US", "es-MX"}
	roomy := DefaultStageLimits()
	roomy.MaxBytes *= 5
	rec := &Recording{}
	staged, err := StageStreamWords(fsys, rec, locales, nil, roomy)
	if err != nil {
		t.Fatalf("record: %v", err)
	}
	rec.Staged = staged
	lim := DefaultStageLimits()
	lim.MaxBytes = staged.Bytes - 1

	if _, err := rec.Replay(&Recording{}, nil, lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("Replay over the limit: %v, want ErrLimit", err)
	}
	restaged := false
	out := &Recording{}
	got, err := ReplayOrStage(rec, out, nil, lim, func() (Staged, error) {
		restaged = true
		if len(out.entries) != 0 {
			t.Fatalf("the stage starts on a sink holding %d entries of the recording", len(out.entries))
		}
		return StageStreamWords(fsys, out, locales, nil, lim)
	})
	if err != nil {
		t.Fatalf("ReplayOrStage: %v", err)
	}
	if !restaged || !slices.Equal(got.Locales, []string{"en-US", "es-ES", "es-US"}) || !slices.Equal(got.Dropped, []string{"es-MX"}) {
		t.Fatalf("restaged %v: Locales %v Dropped %v", restaged, got.Locales, got.Dropped)
	}
	if got.Bytes > lim.MaxBytes {
		t.Fatalf("wrote %d bytes past the %d limit", got.Bytes, lim.MaxBytes)
	}

	// Within the limit the recording is replayed, not the file read again.
	restaged = false
	if _, err := ReplayOrStage(rec, &Recording{}, nil, roomy, func() (Staged, error) { restaged = true; return Staged{}, nil }); err != nil || restaged {
		t.Fatalf("within the limit: err %v, restaged %v", err, restaged)
	}
}
