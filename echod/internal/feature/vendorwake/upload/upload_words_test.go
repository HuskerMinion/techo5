package upload

import (
	"context"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

func buildWordsSystemTar(t *testing.T) []byte {
	t.Helper()
	prop := "ro.product.device=cronos\nro.build.version.incremental=7500123\nro.build.display.id=PS7500/123\n"
	return buildTarImage(t, []tarEntry{
		{name: "system/build.prop", mode: 0o644, data: []byte(prop)},
		{name: "system/bin/linker", mode: 0o755, data: buildARM32ELF(nil)},
		{name: "system/lib/libpryon.so", mode: 0o644, data: buildARM32ELF([]string{"libc.so"})},
		{name: "system/lib/libc.so", mode: 0o644, data: buildARM32ELF(nil)},
		{name: "system/local/models/keyword/en-US/ALEXA/pryon.manifest", mode: 0o644, data: []byte("alexa\n")},
		{name: "system/local/models/keyword/en-US/COMPUTER/pryon.manifest", mode: 0o644, data: []byte("computer\n")},
		{name: "system/local/models/keyword/en-US/COMPUTER/model.onnx", mode: 0o644, data: []byte("computer model\n")},
		{name: "system/local/models/keyword/en-US/ECHO/pryon.manifest", mode: 0o644, data: []byte("echo\n")},
	})
}

// The first copy lists the words the file holds and copies none of them; a copy that asks for one takes
// it, and a later copy asking for another keeps the first.
func TestRunWordsChosenFromTheFile(t *testing.T) {
	t.Run("extractor", func(t *testing.T) { runWordsChosen(t, false) })
	t.Run("in process", func(t *testing.T) { runWordsChosen(t, true) })
}

func runWordsChosen(t *testing.T, inProcess bool) {
	stagingRoot := withTempStagingRoot(t)
	if inProcess {
		t.Cleanup(SetTestInProcessExtract(true))
	}
	storeDir := newTestStore(t)
	img := buildWordsSystemTar(t)
	run := func(words []string) vendorwake.Result {
		t.Helper()
		ctx := context.Background()
		job := newTestJob(t, ctx, &fakeTransport{data: img}, int64(len(img)))
		res, err := RunWithHooks(ctx, job, "cronos", storeDir, nil, Hooks{Words: words})
		if err != nil {
			t.Fatalf("RunWithHooks(%v): %v", words, err)
		}
		assertStagingEmpty(t, stagingRoot)
		return res
	}

	res := run(nil)
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(res.FoundWords.Words(), want) {
		t.Fatalf("FoundWords = %v, want %v", res.FoundWords, want)
	}
	if len(res.Words) != 0 || len(vendorwake.HeldWords(storeDir)) != 0 {
		t.Fatalf("words copied without being chosen: %v", res.Words)
	}

	res = run([]string{"COMPUTER"})
	if !slices.Equal(res.Words, []string{"COMPUTER"}) || !vendorwake.WordAdopted(storeDir, "en-US", "COMPUTER") {
		t.Fatalf("COMPUTER not copied: %v", res.Words)
	}

	res = run([]string{"ECHO"})
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(res.Words, want) || !slices.Equal(vendorwake.HeldWords(storeDir), want) {
		t.Fatalf("after choosing ECHO the store holds %v (result %v), want %v", vendorwake.HeldWords(storeDir), res.Words, want)
	}
}
