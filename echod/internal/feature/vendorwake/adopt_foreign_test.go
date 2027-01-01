package vendorwake

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// otherModelWords is a staged /system from another Echo model: keyword folders only, with its own
// Alexa, which must never be taken.
func otherModelWords(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	kw := filepath.Join(dir, "local", "models", "keyword")
	writeFile(t, filepath.Join(kw, "en-US", "ALEXA", "pryon.manifest"), "other-alexa")
	writeFile(t, filepath.Join(kw, "en-US", "COMPUTER", "pryon.manifest"), "other-computer")
	writeFile(t, filepath.Join(kw, "en-US", "COMPUTER", "nemort", "scorer.bin"), "other-computer-scorer")
	writeFile(t, filepath.Join(kw, "en-US", "AMAZON", "pryon.manifest"), "other-amazon")
	writeFile(t, filepath.Join(kw, "de-DE", "AMAZON", "pryon.manifest"), "other-amazon-de")
	return dir
}

func storeFile(t *testing.T, store, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(store, DirName, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// Words from another model's file join the store's copy; its engine, Alexa and build stay, and a later
// copy from the unit's own source keeps them.
func TestAdoptWordsFromAnotherModel(t *testing.T) {
	store := t.TempDir()
	if _, err := AdoptWords(WordsOptions{WordsDir: otherModelWords(t), StoreDir: store, Words: []string{"COMPUTER"}}); err != ErrNoEngineCopy {
		t.Fatalf("with no engine copy: %v, want ErrNoEngineCopy", err)
	}

	sys := makeFakeSystem(t, "OWN1")
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: wordsInspector()}); err != nil {
		t.Fatal(err)
	}
	if err := RecordFoundWords(store, keywords.Found{"ECHO": {"en-US"}}); err != nil {
		t.Fatal(err)
	}
	other := otherModelWords(t)

	// First pass: list only.
	res, err := AdoptWords(WordsOptions{WordsDir: other, StoreDir: store, Locales: []string{"de-DE"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.WordsOnly || !res.UpToDate || !slices.Equal(res.FoundWords.Words(), []string{"AMAZON", "COMPUTER"}) || len(res.Words) != 0 {
		t.Fatalf("list pass: %+v", res)
	}

	// Second pass: the ticked ones, AMAZON in the device's language.
	res, err = AdoptWords(WordsOptions{WordsDir: other, StoreDir: store, Locales: []string{"de-DE"}, Words: []string{"COMPUTER", "AMAZON"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Words, []string{"AMAZON", "COMPUTER"}) || res.BuildID != "OWN1" {
		t.Fatalf("copy pass: %+v", res)
	}
	if got := storeFile(t, store, "system/local/models/keyword/en-US/ALEXA/pryon.manifest"); got != "en-US-manifest" {
		t.Fatalf("Alexa replaced by the other model's: %q", got)
	}
	if got := storeFile(t, store, "system/lib/libpryon.so"); got != "fake-libpryon" {
		t.Fatalf("engine changed: %q", got)
	}
	if storeFile(t, store, "system/local/models/keyword/de-DE/AMAZON/pryon.manifest") != "other-amazon-de" ||
		storeHas(store, "system/local/models/keyword/en-US/AMAZON/pryon.manifest") ||
		storeFile(t, store, "system/local/models/keyword/en-US/COMPUTER/nemort/scorer.bin") != "other-computer-scorer" {
		t.Fatal("words not copied as chosen")
	}
	if got, ok := OwnFoundWords(store); !ok || !slices.Equal(got.Words(), []string{"ECHO"}) {
		t.Fatalf("own Fire OS word list lost: %v %v", got, ok)
	}

	// The unit's own source again (as at boot): the other model's words stay, the copy is up to date.
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: wordsInspector()})
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpToDate || !slices.Equal(res.Words, []string{"AMAZON", "COMPUTER"}) {
		t.Fatalf("own copy after: %+v", res)
	}
	// A newer own build rewrites the copy and still keeps them.
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=OWN2\n")
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: wordsInspector()})
	if err != nil {
		t.Fatal(err)
	}
	if res.UpToDate || !slices.Equal(res.Words, []string{"AMAZON", "COMPUTER"}) ||
		storeFile(t, store, "system/local/models/keyword/de-DE/AMAZON/pryon.manifest") != "other-amazon-de" {
		t.Fatalf("new own build dropped the words: %+v", res)
	}
	// Let go of: gone.
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, DropWords: []string{"AMAZON"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Words, []string{"COMPUTER"}) || storeHas(store, "system/local/models/keyword/de-DE/AMAZON/pryon.manifest") {
		t.Fatalf("drop: %+v", res)
	}
}
