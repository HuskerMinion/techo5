package extract

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

// A Spanish Echo Show holds Alexa in es-ES, es-US and es-MX: with en-US and the engine that topped the
// copy limit and the whole upload failed (#866). Over the limit the regional variants are left out, the
// least preferred first; en-US and the first requested locale (the one the engine runs in) stay.
func TestStageDropsRegionalVariantsThatDoNotFit(t *testing.T) {
	fsys := makeValidStageMemFS()
	big := bytes.Repeat([]byte{7}, 4096)
	for _, loc := range []string{"es-ES", "es-US", "es-MX"} {
		fsys.addFile("local/models/keyword/"+loc+"/ALEXA/pryon.manifest", []byte(loc+" manifest"))
		fsys.addFile("local/models/keyword/"+loc+"/ALEXA/int8_streaming.onnx", big)
	}
	locales := []string{"es-ES", "es-US", "es-MX"}

	// Room for everything: every variant is copied, as before.
	staged, err := Stage(fsys, t.TempDir(), locales, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if want := []string{"en-US", "es-ES", "es-MX", "es-US"}; !slices.Equal(staged.Locales, want) || len(staged.Dropped) != 0 {
		t.Fatalf("with room: Locales %v Dropped %v, want %v and none", staged.Locales, staged.Dropped, want)
	}
	all := staged.Bytes

	// Room for one variant less: es-MX, the last asked for, is left out.
	lim := DefaultStageLimits()
	lim.MaxBytes = all - 1
	staged, err = Stage(fsys, t.TempDir(), locales, lim)
	if err != nil {
		t.Fatalf("Stage one short: %v", err)
	}
	if !slices.Equal(staged.Locales, []string{"en-US", "es-ES", "es-US"}) || !slices.Equal(staged.Dropped, []string{"es-MX"}) {
		t.Fatalf("one short: Locales %v Dropped %v", staged.Locales, staged.Dropped)
	}

	// Room for en-US and es-ES only: both other variants go, es-ES stays.
	lim.MaxBytes = all - 2*(4096+int64(len("es-MX manifest")))
	staged, err = Stage(fsys, t.TempDir(), locales, lim)
	if err != nil {
		t.Fatalf("Stage two short: %v", err)
	}
	if !slices.Equal(staged.Locales, []string{"en-US", "es-ES"}) || !slices.Equal(staged.Dropped, []string{"es-MX", "es-US"}) {
		t.Fatalf("two short: Locales %v Dropped %v", staged.Locales, staged.Dropped)
	}
	if staged.Bytes > lim.MaxBytes {
		t.Fatalf("wrote %d bytes past the %d limit", staged.Bytes, lim.MaxBytes)
	}

	// Not even the first requested locale fits: the copy fails at the limit, as before.
	lim.MaxBytes -= 2048
	if _, err := Stage(fsys, t.TempDir(), locales, lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("Stage too small: err %v, want ErrLimit", err)
	}
}
