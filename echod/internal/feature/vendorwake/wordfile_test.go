package vendorwake

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A word file holds the store's words alone, and another device that holds the engine copies those
// words from it, byte for byte.
func TestWordFileRoundTrip(t *testing.T) {
	sys := makeFakeSystem(t, "B1")
	kw := filepath.Join(sys, "local", "models", "keyword")
	writeFile(t, filepath.Join(kw, "en-US", "COMPUTER", "pryon.manifest"), "computer-en")
	writeFile(t, filepath.Join(kw, "en-US", "COMPUTER", "sub", "model.bin"), "computer-model")
	writeFile(t, filepath.Join(kw, "de-DE", "ALEXA", "pryon.manifest"), "alexa-de")
	writeFile(t, filepath.Join(kw, "de-DE", "ECHO", "pryon.manifest"), "echo-de")
	from := t.TempDir()
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: from, Locales: []string{"de-DE"}, Words: []string{"ECHO", "COMPUTER"}, Inspector: wordsInspector()}); err != nil {
		t.Fatalf("Adopt: %v", err)
	}

	if _, err := WriteWordFile(&bytes.Buffer{}, t.TempDir(), "athena", nil); !errors.Is(err, ErrNoEngineCopy) {
		t.Fatalf("no store: %v", err)
	}
	if _, err := WriteWordFile(&bytes.Buffer{}, from, "athena", []string{"AMAZON"}); !errors.Is(err, ErrNoWords) {
		t.Fatalf("a word not held: %v", err)
	}
	if _, err := WriteWordFile(&bytes.Buffer{}, from, "../x", nil); err == nil {
		t.Fatal("a board that is not a name taken")
	}
	var buf bytes.Buffer
	got, err := WriteWordFile(&buf, from, "athena", nil)
	if err != nil || !slices.Equal(got, []string{"COMPUTER", "ECHO"}) {
		t.Fatalf("WriteWordFile = %v, %v", got, err)
	}

	// Laid out as a backup's system partition (extract's TestWordFileLayout reads this layout).
	tr := tar.NewReader(bytes.NewReader(buf.Bytes()))
	var names []string
	staged := t.TempDir()
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Typeflag != tar.TypeReg {
			continue
		}
		data, _ := io.ReadAll(tr)
		if h.Name == "system/build.prop" {
			if !strings.Contains(string(data), "ro.product.device=athena\n") || !strings.Contains(string(data), "ro.build.display.id=B1\n") {
				t.Errorf("build.prop %q", data)
			}
			continue
		}
		rel, ok := strings.CutPrefix(h.Name, "system/")
		if !ok || !strings.HasPrefix(rel, "local/models/keyword/") || strings.Contains(rel, "/ALEXA/") {
			t.Errorf("unexpected entry %s", h.Name)
		}
		writeFile(t, filepath.Join(staged, "s", filepath.FromSlash(rel)), string(data))
	}
	if !slices.Contains(names, "system/") || !slices.Contains(names, "system/local/models/keyword/de-DE/ECHO/pryon.manifest") {
		t.Fatalf("entries %v", names)
	}

	to := t.TempDir()
	if _, err := Adopt(Options{SystemDir: makeFakeSystem(t, "B2"), StoreDir: to, Inspector: wordsInspector()}); err != nil {
		t.Fatalf("Adopt to: %v", err)
	}
	res, err := AdoptWords(WordsOptions{WordsDir: filepath.Join(staged, "s"), StoreDir: to, Locales: []string{"de-DE"}, Words: got})
	if err != nil || !slices.Equal(res.Words, got) {
		t.Fatalf("AdoptWords = %+v, %v", res, err)
	}
	for _, rel := range []string{
		"system/local/models/keyword/de-DE/ECHO/pryon.manifest",
		"system/local/models/keyword/en-US/COMPUTER/pryon.manifest",
		"system/local/models/keyword/en-US/COMPUTER/sub/model.bin",
	} {
		a, errA := os.ReadFile(filepath.Join(from, DirName, filepath.FromSlash(rel)))
		b, errB := os.ReadFile(filepath.Join(to, DirName, filepath.FromSlash(rel)))
		if errA != nil || errB != nil || !bytes.Equal(a, b) {
			t.Errorf("%s: %v %v differs", rel, errA, errB)
		}
	}
}
