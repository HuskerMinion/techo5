package extract

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// From an update file the engine's libraries are found wave by wave after the models are planned: the
// regional variants are copied last, as far as what is left of the limit allows, so a big library found
// late leaves out a variant rather than failing the copy (#866, [review] on 2185e96e3).
func TestStageBlockOTADropsVariantsAfterLateLibrary(t *testing.T) {
	bp := []byte("ro.product.device=checkers\nro.build.version.incremental=7654\nro.build.display.id=PS7654/100\n")
	variant := bytes.Repeat([]byte("V"), 3000)
	raw := stageTestBuildExt4Image(t, []stageTestExt4File{
		{path: "build.prop", data: bp},
		{path: "bin/linker", data: stageTestBuildARM32ELF(nil, 256)},
		{path: "lib/libpryon_v2.so", data: stageTestBuildARM32ELF([]string{"libbig.so"}, 128)},
		{path: "lib/libPryonDetector.so", data: stageTestBuildARM32ELF(nil, 128)},
		// Found only in the first DT_NEEDED wave, after the models were planned.
		{path: "lib/libbig.so", data: stageTestBuildARM32ELF(nil, 6000)},
		{path: "local/models/keyword/en-US/ALEXA/pryon.manifest", data: []byte("en-US manifest")},
		{path: "local/models/keyword/es-ES/ALEXA/m.onnx", data: variant},
		{path: "local/models/keyword/es-US/ALEXA/m.onnx", data: variant},
		{path: "local/models/keyword/es-MX/ALEXA/m.onnx", data: variant},
	})
	zdata := stageTestBuildAscendingBlockOTAZip(t, raw)
	open := func() FS {
		fsys, _, err := OpenSystem(bytes.NewReader(zdata), int64(len(zdata)), DefaultLimits(), nil)
		if err != nil {
			t.Fatalf("OpenSystem: %v", err)
		}
		if mp, _ := unwrapMultiPass(fsys); mp == nil {
			t.Fatalf("expected a multi-pass source, got %T", fsys)
		}
		return fsys
	}
	locales := []string{"es-ES", "es-US", "es-MX"}

	staged, err := Stage(open(), t.TempDir(), locales, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if want := []string{"en-US", "es-ES", "es-MX", "es-US"}; !slices.Equal(staged.Locales, want) || len(staged.Dropped) != 0 {
		t.Fatalf("with room: Locales %v Dropped %v, want %v and none", staged.Locales, staged.Dropped, want)
	}

	// One byte short of everything: only the least preferred variant goes, though the plan before the
	// late library looked as if everything fit.
	lim := DefaultStageLimits()
	lim.MaxBytes = staged.Bytes - 1
	dst := t.TempDir()
	staged, err = Stage(open(), dst, locales, lim)
	if err != nil {
		t.Fatalf("Stage one short: %v", err)
	}
	if !slices.Equal(staged.Locales, []string{"en-US", "es-ES", "es-US"}) || !slices.Equal(staged.Dropped, []string{"es-MX"}) {
		t.Fatalf("one short: Locales %v Dropped %v", staged.Locales, staged.Dropped)
	}
	if staged.Bytes > lim.MaxBytes {
		t.Fatalf("wrote %d bytes past the %d limit", staged.Bytes, lim.MaxBytes)
	}
	got := assertStageTreeCleanModes(t, dst)
	if !slices.Contains(got, "lib/libbig.so") || slices.Contains(got, "local/models/keyword/es-MX/ALEXA/m.onnx") {
		t.Fatalf("staged files = %v", got)
	}

	// The pass budget spent by the engine and the required models: the variants are left out, with no
	// folder of theirs behind, and the copy the core made stands ([review] on d488b033f).
	coreFS := open()
	if _, err := Stage(coreFS, t.TempDir(), []string{"es-ES"}, DefaultStageLimits()); err != nil {
		t.Fatalf("Stage core only: %v", err)
	}
	mp, _ := unwrapMultiPass(coreFS)
	prev := stageMaxPasses
	stageMaxPasses = mp.mp.Passes()
	defer func() { stageMaxPasses = prev }()
	dst = t.TempDir()
	staged, err = Stage(open(), dst, locales, DefaultStageLimits())
	if err != nil {
		t.Fatalf("Stage with the pass budget spent: %v", err)
	}
	if !slices.Equal(staged.Locales, []string{"en-US", "es-ES"}) || !slices.Equal(staged.Dropped, []string{"es-MX", "es-US"}) {
		t.Fatalf("budget spent: Locales %v Dropped %v", staged.Locales, staged.Dropped)
	}
	for _, f := range assertStageTreeCleanModes(t, dst) {
		if strings.Contains(f, "/es-US/") || strings.Contains(f, "/es-MX/") {
			t.Fatalf("a left-out variant's file was staged: %s", f)
		}
	}
	for _, d := range []string{"es-US", "es-MX"} {
		if _, err := os.Stat(filepath.Join(dst, "local/models/keyword", d)); !os.IsNotExist(err) {
			t.Fatalf("left-out %s has a folder: %v", d, err)
		}
	}
}
