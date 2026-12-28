package vendorwake

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func wordsInspector() fakeInspector {
	return fakeInspector{byName: map[string]ELFInfo{
		"linker":      arm32(),
		"libpryon.so": arm32("libc.so"),
		"libc.so":     arm32(),
	}}
}

func storeHas(store, rel string) bool {
	_, err := os.Stat(filepath.Join(store, DirName, filepath.FromSlash(rel)))
	return err == nil
}

// A word is copied only when asked for, once, in the device's language when the source has it there;
// later copies keep it unless it is let go of.
func TestAdoptWords(t *testing.T) {
	sys := makeFakeSystem(t, "B1")
	kw := filepath.Join(sys, "local", "models", "keyword")
	writeFile(t, filepath.Join(kw, "en-US", "COMPUTER", "pryon.manifest"), "computer-en")
	writeFile(t, filepath.Join(kw, "en-US", "COMPUTER", "sub", "model.bin"), "computer-model")
	writeFile(t, filepath.Join(kw, "de-DE", "ALEXA", "pryon.manifest"), "alexa-de")
	writeFile(t, filepath.Join(kw, "de-DE", "ECHO", "pryon.manifest"), "echo-de")
	writeFile(t, filepath.Join(kw, "en-US", "STOP", "pryon.manifest"), "not-a-word")
	writeFile(t, filepath.Join(kw, "en-US", "EMPTY", "readme"), "no manifest")
	store := t.TempDir()

	// Nothing asked: Alexa only, as before, and the words found are listed.
	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"de-DE"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if len(res.Words) != 0 || storeHas(store, "system/local/models/keyword/en-US/ECHO/pryon.manifest") {
		t.Fatalf("a word was copied without being asked for: %v", res.Words)
	}
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(res.FoundWords.Words(), want) {
		t.Fatalf("FoundWords = %v, want %v", res.FoundWords, want)
	}

	// Asked for: ECHO from German (the device's language), COMPUTER from en-US (German has none).
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"de-DE"}, Words: []string{"ECHO", "COMPUTER"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatalf("Adopt with words: %v", err)
	}
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(res.Words, want) {
		t.Fatalf("Words = %v, want %v", res.Words, want)
	}
	for _, rel := range []string{
		"system/local/models/keyword/de-DE/ECHO/pryon.manifest",
		"system/local/models/keyword/en-US/COMPUTER/pryon.manifest",
		"system/local/models/keyword/en-US/COMPUTER/sub/model.bin",
	} {
		if !storeHas(store, rel) {
			t.Errorf("%s not copied", rel)
		}
	}
	if storeHas(store, "system/local/models/keyword/en-US/ECHO/pryon.manifest") {
		t.Error("ECHO copied twice (en-US beside German)")
	}
	if got := AdoptedWords(store, "de-DE"); !slices.Equal(got, []string{"ALEXA", "ECHO"}) {
		t.Errorf("AdoptedWords(de-DE) = %v", got)
	}

	// A later copy with no words asked keeps them.
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"de-DE"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatalf("Adopt again: %v", err)
	}
	if want := []string{"COMPUTER", "ECHO"}; !slices.Equal(res.Words, want) {
		t.Fatalf("words not kept: %v", res.Words)
	}

	// Let go of.
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Locales: []string{"de-DE"}, DropWords: []string{"ECHO"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatalf("Adopt dropping: %v", err)
	}
	if !slices.Equal(res.Words, []string{"COMPUTER"}) || storeHas(store, "system/local/models/keyword/de-DE/ECHO/pryon.manifest") {
		t.Fatalf("ECHO not let go of: %v", res.Words)
	}

	// A word the source does not hold is not copied, and is no error.
	res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Words: []string{"AMAZON"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatalf("Adopt with a word not in the source: %v", err)
	}
	if slices.Contains(res.Words, "AMAZON") {
		t.Fatal("AMAZON reported copied")
	}
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Words: []string{"../ALEXA"}, Inspector: wordsInspector()}); err == nil {
		t.Fatal("Adopt accepted a word that is not a folder name")
	}
}

// A word the source has only in a language that is neither the device's nor US English is listed and copied in
// it, and a later copy leaves a word the store holds in the language it is in.
func TestAdoptWordInAnotherLanguage(t *testing.T) {
	kwIn := func(dir string) string { return filepath.Join(dir, "local", "models", "keyword") }
	sys := makeFakeSystem(t, "B1")
	writeFile(t, filepath.Join(kwIn(sys), "de-DE", "ZIGGY", "pryon.manifest"), "ziggy-de")
	writeFile(t, filepath.Join(kwIn(sys), "fr-FR", "ZIGGY", "pryon.manifest"), "ziggy-fr")
	german := "system/local/models/keyword/de-DE/ZIGGY/pryon.manifest"

	store := t.TempDir()
	res, err := Adopt(Options{SystemDir: sys, StoreDir: store, Words: []string{"ZIGGY"}, Inspector: wordsInspector()})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.FoundWords["ZIGGY"], []string{"de-DE", "fr-FR"}) || !slices.Equal(res.Words, []string{"ZIGGY"}) || !storeHas(store, german) {
		t.Fatalf("%+v", res)
	}
	if got := WordLocale(store, "en-US", "ZIGGY"); got != "de-DE" {
		t.Errorf("the word runs in %q", got)
	}
	if res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: wordsInspector()}); err != nil || !res.UpToDate || !storeHas(store, german) {
		t.Fatalf("again: %+v, %v", res, err)
	}

	// Another Echo's US English word stays, though this unit's own Fire OS has it in German.
	store = t.TempDir()
	if _, err := Adopt(Options{SystemDir: sys, StoreDir: store, Inspector: wordsInspector()}); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	writeFile(t, filepath.Join(kwIn(other), "en-US", "ZIGGY", "pryon.manifest"), "ziggy-us")
	if _, err := AdoptWords(WordsOptions{WordsDir: other, StoreDir: store, Words: []string{"ZIGGY"}}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(sys, "build.prop"), "ro.build.display.id=B2\n")
	if res, err = Adopt(Options{SystemDir: sys, StoreDir: store, Words: []string{"ZIGGY"}, Inspector: wordsInspector()}); err != nil {
		t.Fatal(err)
	}
	if storeHas(store, german) || storeFile(t, store, "system/local/models/keyword/en-US/ZIGGY/pryon.manifest") != "ziggy-us" {
		t.Fatalf("the word changed language: %+v", res)
	}
}
