package vendorwake

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// The words a copy from the unit's own Fire OS found are kept for its build only.
func TestOwnFoundWords(t *testing.T) {
	store := t.TempDir()
	if err := RecordFoundWords(store, keywords.Found{"ECHO": {"en-US"}}); err == nil {
		t.Fatal("recorded words with no copy")
	}
	writeManifest(t, store, Locale)
	writeStoreManifest(t, store, "PS1", []string{Locale}, nil)
	if _, ok := OwnFoundWords(store); ok {
		t.Fatal("a list before any was recorded")
	}
	if err := RecordFoundWords(store, keywords.Found{"ECHO": {"en-US", "de-DE", "../x"}, "ALEXA": {"en-US"}, "COMPUTER": {"en-US"}, "bad/x": {"en-US"}}); err != nil {
		t.Fatal(err)
	}
	if got, ok := OwnFoundWords(store); !ok || !slices.Equal(got.Words(), []string{"COMPUTER", "ECHO"}) || !slices.Equal(got["ECHO"], []string{"en-US", "de-DE"}) {
		t.Fatalf("OwnFoundWords = %v, %v", got, ok)
	}
	if err := RecordFoundWords(store, nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := OwnFoundWords(store); !ok || len(got) != 0 {
		t.Fatalf("an empty list read back as %v, %v", got, ok)
	}
	// A list from before it held languages missed words: the page offers to look again.
	if err := writeStoreFile(store, FoundWordsName, []byte(`{"build":"PS1","words":["ECHO"]}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := OwnFoundWords(store); ok {
		t.Fatal("a list without languages was taken")
	}
	if err := RecordFoundWords(store, keywords.Found{"ECHO": {"en-US"}}); err != nil {
		t.Fatal(err)
	}
	writeStoreManifest(t, store, "PS2", []string{Locale}, nil)
	if _, ok := OwnFoundWords(store); ok {
		t.Fatal("a list from another Fire OS build was taken")
	}
}

// AdoptOwn runs the Dot's script with the ticked words and the locales the store already holds; with no
// words the option is left out, so an older script still runs.
func TestAdoptOwnPassesWords(t *testing.T) {
	store := t.TempDir()
	writeManifest(t, store, Locale)
	writeManifest(t, store, "de-DE")
	writeStoreManifest(t, store, "PS1", []string{"de-DE", Locale}, nil)
	withAdoptScript(t)
	var gotLocales, gotWords []string
	swap(t, &adoptRun, func(_ context.Context, locales, words string) (string, int, error) {
		gotLocales = append(gotLocales, locales)
		gotWords = append(gotWords, words)
		return "", 0, nil
	})
	if err := AdoptOwn(context.Background(), store, []string{"ECHO", "COMPUTER"}); err != nil {
		t.Fatal(err)
	}
	if err := AdoptOwn(context.Background(), store, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gotLocales, []string{"de-DE", "de-DE"}) || !slices.Equal(gotWords, []string{"ECHO,COMPUTER", ""}) {
		t.Fatalf("script got locales %q words %q", gotLocales, gotWords)
	}
	if err := AdoptOwn(context.Background(), store, []string{"../x"}); err == nil {
		t.Fatal("a bad word reached the script")
	}
}

// A Dot converted to TECHO5 only, or one whose script found no Fire OS, offers no copy from it.
func TestOwnFireOS(t *testing.T) {
	t.Cleanup(func() { noFireOS.Store(false) })
	store := t.TempDir()
	swap(t, &StoreDir, store)
	withoutAdoptScript(t)
	if OwnFireOS() {
		t.Fatal("own Fire OS without the adopt script")
	}
	withAdoptScript(t)
	if !OwnFireOS() {
		t.Fatal("no own Fire OS on a Dot that has one")
	}
	swap(t, &adoptRun, func(_ context.Context, _, _ string) (string, int, error) { return "", 5, nil })
	if err := AdoptOwn(context.Background(), store, nil); err == nil || !strings.Contains(err.Error(), "setup page") || OwnFireOS() {
		t.Fatalf("after exit 5: err %v, OwnFireOS %v", err, OwnFireOS())
	}
	noFireOS.Store(false)
	if err := os.WriteFile(filepath.Join(store, slotVolumesName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if OwnFireOS() {
		t.Fatal("own Fire OS on a Dot converted to TECHO5 only")
	}
	if err := os.WriteFile(filepath.Join(store, slotVolumesName), []byte("system_b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !OwnFireOS() {
		t.Fatal("no own Fire OS on a Dot whose second slot is on system_b")
	}
}
