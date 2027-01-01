package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
)

type streamFile struct{ rel, data string }

func browserStream(t *testing.T, device string, wordsOnly bool, files ...streamFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	sw := extractproto.NewStreamWriter(&buf)
	if err := sw.WriteHeader(extractproto.Header{Kind: string(extract.SourceTWRPTar), Device: device, Build: "1"}); err != nil {
		t.Fatal(err)
	}
	var total int64
	models := 0
	for _, f := range files {
		total += int64(len(f.data))
		if strings.HasPrefix(f.rel, "local/models/") {
			models++
		}
		if err := sw.WriteFile(f.rel, 0o644, int64(len(f.data)), strings.NewReader(f.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sw.WriteEnd(extractproto.End{ErrKind: extractproto.ErrKindOK, Files: len(files), ModelFiles: models, Bytes: total, WordsOnly: wordsOnly}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The device takes from the browser's stream only the asked words' keyword folders, from a file for
// an Echo it knows, and nothing when the stream holds anything else.
func TestReceiveBrowserWords(t *testing.T) {
	stage := t.TempDir()
	oldStage, oldAdopt := vendorWakeBrowserStage, vendorWakeAdoptWords
	t.Cleanup(func() { vendorWakeBrowserStage, vendorWakeAdoptWords = oldStage, oldAdopt })
	vendorWakeBrowserStage = filepath.Join(stage, "browser-words")
	var gotOpts *vendorwake.WordsOptions
	var stagedFiles []string
	vendorWakeAdoptWords = func(o vendorwake.WordsOptions) (vendorwake.Result, error) {
		gotOpts = &o
		stagedFiles = nil
		_ = filepath.WalkDir(o.WordsDir, func(p string, d os.DirEntry, _ error) error {
			if d != nil && d.Type().IsRegular() {
				rel, _ := filepath.Rel(o.WordsDir, p)
				stagedFiles = append(stagedFiles, filepath.ToSlash(rel))
			}
			return nil
		})
		return vendorwake.Result{Words: o.Words}, nil
	}
	computer := streamFile{"local/models/keyword/en-US/COMPUTER/pryon.manifest", "c"}
	scorer := streamFile{"local/models/keyword/en-US/COMPUTER/nemort/scorer.bin", "s"}

	res, err := receiveBrowserFiles(context.Background(), bytes.NewReader(browserStream(t, "cronos", true, computer, scorer)), "biscuit", []string{"COMPUTER"}, false)
	if err != nil {
		t.Fatalf("good stream: %v", err)
	}
	if gotOpts == nil || !slices.Equal(res.Words, []string{"COMPUTER"}) || len(stagedFiles) != 2 {
		t.Fatalf("good stream: %+v %v", res, stagedFiles)
	}
	if _, err := os.Stat(vendorWakeBrowserStage); !os.IsNotExist(err) {
		t.Fatalf("staging left behind: %v", err)
	}

	for _, tc := range []struct {
		name      string
		device    string
		wordsOnly bool
		words     []string
		files     []streamFile
		wrong     bool
	}{
		{"not words-only", "cronos", false, []string{"COMPUTER"}, []streamFile{computer}, false},
		{"unknown device", "pixel", true, []string{"COMPUTER"}, []streamFile{computer}, true},
		{"a library", "cronos", true, []string{"COMPUTER"}, []streamFile{computer, {"lib/libpryon.so", "x"}}, false},
		{"a word not asked", "cronos", true, []string{"COMPUTER"}, []streamFile{computer, {"local/models/keyword/en-US/ECHO/pryon.manifest", "e"}}, false},
		{"another model's Alexa", "cronos", true, []string{"COMPUTER"}, []streamFile{computer, {"local/models/keyword/en-US/ALEXA/pryon.manifest", "a"}}, false},
		{"no words", "cronos", true, []string{"COMPUTER"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotOpts = nil
			_, err := receiveBrowserFiles(context.Background(), bytes.NewReader(browserStream(t, tc.device, tc.wordsOnly, tc.files...)), "biscuit", tc.words, false)
			if err == nil || gotOpts != nil {
				t.Fatalf("taken: err %v, adopted %v", err, gotOpts != nil)
			}
			if tc.wrong && !errors.Is(err, extract.ErrWrongBoard) {
				t.Fatalf("err %v, want a wrong board", err)
			}
			if _, err := os.Stat(vendorWakeBrowserStage); !os.IsNotExist(err) {
				t.Fatalf("staging left behind: %v", err)
			}
		})
	}
}

// A full copy is taken only from a file whose own build.prop, read on the device, is for this board and
// agrees with what the browser said, as a full stream, and goes to Adopt with the words asked.
func TestReceiveBrowserFull(t *testing.T) {
	stage := t.TempDir()
	oldStage, oldAdopt := vendorWakeBrowserStage, vendorWakeAdopt
	t.Cleanup(func() { vendorWakeBrowserStage, vendorWakeAdopt = oldStage, oldAdopt })
	vendorWakeBrowserStage = filepath.Join(stage, "browser-words")
	var got *vendorwake.Options
	vendorWakeAdopt = func(o vendorwake.Options) (vendorwake.Result, error) {
		got = &o
		return vendorwake.Result{Found: true, Words: o.Words}, nil
	}
	alexa := streamFile{"local/models/keyword/en-US/ALEXA/pryon.manifest", "a"}
	files := []streamFile{{"build.prop", "ro.product.device=biscuit\nro.build.display.id=X\n"}, alexa}
	if _, err := receiveBrowserFiles(context.Background(), bytes.NewReader(browserStream(t, "biscuit", false, files...)), "biscuit", []string{"COMPUTER"}, true); err != nil {
		t.Fatalf("own model: %v", err)
	}
	if got == nil || !slices.Contains(got.Words, "COMPUTER") || got.SystemDir != vendorWakeBrowserStage {
		t.Fatalf("Adopt got %+v", got)
	}
	for name, tc := range map[string]struct {
		device    string
		wordsOnly bool
		files     []streamFile
	}{
		"another model":                      {"cronos", false, files},
		"a words-only stream":                {"biscuit", true, files},
		"no build.prop":                      {"biscuit", false, []streamFile{alexa}},
		"a build.prop naming no device":      {"biscuit", false, []streamFile{{"build.prop", "ro.build.display.id=X\n"}, alexa}},
		"another model's build.prop":         {"biscuit", false, []streamFile{{"build.prop", "ro.product.device=cronos\n"}, alexa}},
		"a claim the build.prop contradicts": {"biscuit_puffin", false, files},
	} {
		got = nil
		if _, err := receiveBrowserFiles(context.Background(), bytes.NewReader(browserStream(t, tc.device, tc.wordsOnly, tc.files...)), "biscuit", nil, true); err == nil || got != nil {
			t.Fatalf("%s taken: %v", name, err)
		}
	}
}
