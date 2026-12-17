package wake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/detect/assets"
)

// realModel is a microWakeWord model the engine loads: the stop word the daemon carries.
func realModel(t *testing.T) []byte {
	t.Helper()
	path, err := assets.Stop(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const goodManifest = `{"type":"micro","wake_word":"Hey Computer","author":"someone","model":"../../outside.tflite",
 "trained_languages":["en","en-GB"],"version":2,
 "micro":{"probability_cutoff":0.97,"sliding_window_size":5,"feature_step_size":10,"tensor_arena_size":30000}}`

// A model sent from the setup page is kept under an id made from its phrase, beside the others, and
// is offered with them at once. The name its manifest gives the model is not used for anything.
func TestAWakeWordFromTheSetupPage(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "models")
	l := NewLibrary(dir)

	m, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "hey_computer" || m.Phrase != "Hey Computer" || !m.Uploaded || m.Kind != KindMicroWakeWord {
		t.Errorf("kept as %+v", m)
	}
	if m.Path != filepath.Join(dir, "hey_computer.tflite") {
		t.Errorf("the model is at %s", m.Path)
	}
	if _, err := os.Stat(filepath.Join(root, "outside.tflite")); err == nil {
		t.Error("the manifest's own model name was used as a path")
	}

	var man map[string]any
	b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.json"))
	if err := json.Unmarshal(b, &man); err != nil || man["techo5_uploaded"] != true || man["model"] != "hey_computer.tflite" {
		t.Errorf("manifest written as %s (%v)", b, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("the model directory holds %d files, want the model and its manifest", len(entries))
	}

	words, _ := l.Advertise()
	if len(words) != 1 || words[0].ID != "hey_computer" || words[0].Phrase != "Hey Computer" {
		t.Errorf("advertised %+v", words)
	}

	// The same phrase again replaces it; a purge of the cache leaves it, since nothing can be
	// downloaded to put it back.
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Errorf("sending it again: %v", err)
	}
	if gone, _ := l.Purge(nil); gone != 0 {
		t.Errorf("a purge deleted %d models sent from the page", gone)
	}

	if err := l.RemoveOwn("hey_computer", nil); err != nil {
		t.Fatal(err)
	}
	if len(l.Ours()) != 0 {
		t.Errorf("still has %+v", l.Ours())
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left %d files behind", len(entries))
	}
}

// What the engine could not use, or that is not a microWakeWord model at all, is refused with a
// reason, and nothing is left on disk.
func TestAWakeWordThatWillNotRunIsRefused(t *testing.T) {
	model := realModel(t)
	withMicro := func(m string) string {
		return `{"type":"micro","wake_word":"Hey Computer","micro":` + m + `}`
	}
	for what, c := range map[string]struct {
		manifest string
		model    []byte
		says     string
	}{
		"not JSON":              {"wake_word: hey", model, "could not be read"},
		"no type":               {`{"wake_word":"Hey","micro":{}}`, model, `"type": "micro"`},
		"an openWakeWord type":  {`{"type":"openWakeWord","wake_word":"Hey","micro":{}}`, model, `"type": "micro"`},
		"no micro section":      {`{"type":"micro","wake_word":"Hey"}`, model, `"micro"`},
		"no phrase":             {`{"type":"micro","wake_word":"  ","micro":{}}`, model, "wake_word"},
		"a control character":   {`{"type":"micro","wake_word":"Hey\u0007there","micro":{}}`, model, "control"},
		"a direction override":  {`{"type":"micro","wake_word":"Hey \u202eretupmoc","micro":{}}`, model, "text-direction"},
		"a zero-width space":    {`{"type":"micro","wake_word":"Hey\u200bComputer","micro":{}}`, model, "invisible"},
		"a long phrase":         {`{"type":"micro","wake_word":"` + strings.Repeat("a", 61) + `","micro":{}}`, model, "at most"},
		"a bad language":        {`{"type":"micro","wake_word":"Hey","trained_languages":["en; rm -rf"],"micro":{}}`, model, "language tag"},
		"a step it cannot run":  {withMicro(`{"feature_step_size":15}`), model, "feature_step_size"},
		"a window out of range": {withMicro(`{"sliding_window_size":1000}`), model, "sliding_window_size"},
		"a manifest too big":    {withMicro(`{}`) + strings.Repeat(" ", MaxOwnManifest), model, "bigger"},
		"a model too big":       {withMicro(`{}`), append(bytes.Clone(model), make([]byte, MaxOwnModel)...), "bigger"},
		"not a model":           {withMicro(`{}`), []byte("this is a note, not a model, honestly"), "not a TensorFlow Lite"},
		"a model that lies":     {withMicro(`{}`), badInputModel(), "microWakeWord"},
		"a truncated model":     {withMicro(`{}`), model[:200], ""},
	} {
		dir := filepath.Join(t.TempDir(), "models")
		l := NewLibrary(dir)
		_, _, err := l.AddOwn([]byte(c.manifest), c.model, nil, nil)
		if err == nil {
			t.Errorf("%s was kept", what)
			continue
		}
		if !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", what, err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%s left %d files behind", what, len(entries))
		}
	}
}

// The page never overwrites or removes a model it did not send: the image's own, Home Assistant's, or
// anything named by a path.
func TestOnlyWhatThePageSentIsThePagesToChange(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "okay_nabu", `{"wake_word":"Okay Nabu"}`, 100)
	l := NewLibrary(dir)

	_, _, err := l.AddOwn([]byte(`{"type":"micro","wake_word":"Okay, Nabu!","micro":{}}`), realModel(t), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "did not come from this page") {
		t.Errorf("a phrase that would replace the image's model: %v", err)
	}
	for _, id := range []string{"okay_nabu", "", "..", "../okay_nabu", "x/../../okay_nabu", `..\okay_nabu`, "nothing_here"} {
		if err := l.RemoveOwn(id, nil); err == nil {
			t.Errorf("%q was removed", id)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "okay_nabu.tflite")); err != nil {
		t.Errorf("the image's model is gone: %v", err)
	}

	// A phrase that looks like a path is only ever a name.
	m, _, err := l.AddOwn([]byte(`{"type":"micro","wake_word":"../../etc/passwd","micro":{}}`), realModel(t), nil, nil)
	if err != nil || m.ID != "etc_passwd" || filepath.Dir(m.Path) != dir {
		t.Errorf("kept as %q at %s (%v)", m.ID, m.Path, err)
	}
}

// Home Assistant's config cannot make a model it hands over look like one the page sent, which would
// keep it from the cache purge and let the page delete it.
func TestAnAdoptedModelIsNeverThePages(t *testing.T) {
	dir := t.TempDir()
	_, offer := served(t, `{"type":"micro","wake_word":"x","model":"test_model.tflite","techo5_uploaded":true,"micro":{}}`, []byte("model"))
	m, err := Adopt(context.Background(), dir, offer)
	if err != nil {
		t.Fatal(err)
	}
	if m.Uploaded {
		t.Error("an adopted model was taken as sent from the page")
	}
}

func TestThePageKeepsOnlySoMany(t *testing.T) {
	dir := t.TempDir()
	for i := range MaxOwnModels {
		put(t, dir, fmt.Sprintf("word_%d", i), `{"wake_word":"Word","techo5_uploaded":true}`, 10)
	}
	l := NewLibrary(dir)
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err == nil || !strings.Contains(err.Error(), "remove one first") {
		t.Errorf("one more than the most: %v", err)
	}
}

func TestOwnIDIsAPlainName(t *testing.T) {
	for phrase, want := range map[string]string{
		"Hey Jarvis":                "hey_jarvis",
		"  Okay,   Computer!  ":     "okay_computer",
		"../../etc/passwd":          "etc_passwd",
		`C:\Windows`:                "c_windows",
		"Ça va":                     "ca_va",
		"Hé, Jarvis":                "he_jarvis",
		"Straße Øst":                "strasse_ost",
		"Ｈｅｙ ﬁx":                    "hey_fix",
		"Łódź":                      "lodz",
		strings.Repeat("abcd ", 10): "abcd_abcd_abcd_abcd_abcd_abcd_abcd_abcd",
	} {
		if got := OwnID(phrase); got != want {
			t.Errorf("%q: %q, want %q", phrase, got, want)
		}
	}
	// A phrase with no Latin letters still gets a name, and always the same one.
	a, b := OwnID("안녕 컴퓨터"), OwnID("안녕 컴퓨터")
	if a != b || !strings.HasPrefix(a, "own_") || strings.ContainsAny(a, `/\.:`) {
		t.Errorf("%q, %q", a, b)
	}
}

// What an upload a power cut stopped left in the model directory is deleted as the library is made,
// which is at the daemon's start, and the models beside it are not touched.
func TestAnUnfinishedUploadIsSweptAtStart(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".upload-123", ".upload-456", "okay_nabu.tflite", "okay_nabu.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	NewLibrary(dir)
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, " ") != "okay_nabu.json okay_nabu.tflite" {
		t.Errorf("left %v", left)
	}
}

// A model a slot is listening for is not removed, whether the slot has it as saved or a selection that
// asks for it is under way: the check and the delete are one step under the library's lock, which a
// selection takes too, so neither can come between them.
func TestAModelBeingListenedForIsNotRemoved(t *testing.T) {
	l := NewLibrary(t.TempDir())
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Fatal(err)
	}

	saved := func(id string) bool { return id == "hey_computer" }
	if err := l.RemoveOwn("hey_computer", saved); !errors.Is(err, ErrListening) {
		t.Errorf("removed while a slot listens for it: %v", err)
	}

	l.Ensure([]string{"okay_nabu", "hey_computer"})
	if err := l.RemoveOwn("hey_computer", nil); !errors.Is(err, ErrListening) {
		t.Errorf("removed while a selection asks for it: %v", err)
	}

	l.Ensure([]string{"okay_nabu"})
	if err := l.RemoveOwn("hey_computer", nil); err != nil {
		t.Errorf("once nothing asks for it: %v", err)
	}
}

// A model a selection asked for and the engine refused is in no slot, so once the selection is over it
// can be removed and sent again. It used to count as in use until the next selection.
func TestAModelTheEngineRefusedIsNotInUse(t *testing.T) {
	l := NewLibrary(t.TempDir())
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Fatal(err)
	}

	l.Ensure([]string{"okay_nabu", "hey_computer"})
	l.Loaded([]string{"okay_nabu"})
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Errorf("refused by the engine, it cannot be sent again: %v", err)
	}
	if err := l.RemoveOwn("hey_computer", nil); err != nil {
		t.Errorf("refused by the engine, it cannot be removed: %v", err)
	}

	// One the engine took stays in use.
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Fatal(err)
	}
	l.Ensure([]string{"hey_computer"})
	l.Loaded([]string{"hey_computer"})
	if err := l.RemoveOwn("hey_computer", nil); !errors.Is(err, ErrListening) {
		t.Errorf("removed while the engine has it loaded: %v", err)
	}
}

// Sending the same phrase again replaces the model, except, with no Swap to load it again, while a
// slot is listening for it: the engine has the old one loaded, and would go on running it under the new
// one's name.
func TestAModelBeingListenedForIsNotReplaced(t *testing.T) {
	l := NewLibrary(t.TempDir())
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Fatal(err)
	}
	saved := func(id string) bool { return id == "hey_computer" }
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), saved, nil); err == nil || !strings.Contains(err.Error(), "listening") {
		t.Errorf("replaced while a slot listens for it: %v", err)
	}
	// A new phrase is not a replacement, so a slot listening for something else does not matter.
	other := strings.Replace(goodManifest, "Hey Computer", "Hey Device", 1)
	if _, _, err := l.AddOwn([]byte(other), realModel(t), saved, nil); err != nil {
		t.Errorf("a new phrase: %v", err)
	}
}

// swapping gives a library a Swap that runs the replacement and, for the id it names, reports took;
// one that was not taken is undone, as detection does when the slot will not load the new model. It
// reports the ids the replacements named.
func swapping(l *Library, took bool) *[]string {
	var named []string
	l.SetSwap(func(replace func() (string, func() error)) error {
		id, undo := replace()
		if id == "" {
			return nil
		}
		named = append(named, id)
		if took {
			return nil
		}
		if err := undo(); err != nil {
			return UndoFailed(err)
		}
		return ErrKeptOld
	})
	return &named
}

// With detection's Swap, a model a slot is listening for is replaced in place: somebody who retrains
// their word does not have to choose another first and back again after.
func TestAModelBeingListenedForIsReplacedInPlace(t *testing.T) {
	dir := t.TempDir()
	l := NewLibrary(dir)
	first := realModel(t)
	if _, _, err := l.AddOwn([]byte(goodManifest), first, nil, nil); err != nil {
		t.Fatal(err)
	}
	named := swapping(l, true)
	saved := func(id string) bool { return id == "hey_computer" }

	second := append(bytes.Clone(first), make([]byte, 64)...) // still a model, a different file
	m, did, err := l.AddOwn([]byte(goodManifest), second, saved, nil)
	if err != nil || did != Replaced || m.ID != "hey_computer" {
		t.Fatalf("replacing the one listened for = %+v, %v, %v", m, did, err)
	}
	if len(*named) != 1 || (*named)[0] != "hey_computer" {
		t.Errorf("swapped %v, want hey_computer loaded again", *named)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.tflite")); !bytes.Equal(b, second) {
		t.Error("the new model is not on disk")
	}

	// A new phrase replaces nothing, so no slot is loaded again.
	other := strings.Replace(goodManifest, "Hey Computer", "Hey Device", 1)
	if _, did, err := l.AddOwn([]byte(other), first, saved, nil); err != nil || did != Added {
		t.Errorf("a new phrase = %v, %v", did, err)
	}
	if len(*named) != 1 {
		t.Errorf("swapped %v for a word that replaced nothing", *named)
	}
}

// A new model the slot will not load is undone: the model and manifest sent before are put back, so the
// device goes on listening for the word it had, and the upload is reported failed.
func TestAReplacementTheSlotWillNotLoadPutsTheOldOneBack(t *testing.T) {
	dir := t.TempDir()
	l := NewLibrary(dir)
	first := realModel(t)
	if _, _, err := l.AddOwn([]byte(goodManifest), first, nil, nil); err != nil {
		t.Fatal(err)
	}
	manifestWas, _ := os.ReadFile(filepath.Join(dir, "hey_computer.json"))
	swapping(l, false)

	second := append(bytes.Clone(first), make([]byte, 64)...)
	changed := strings.Replace(goodManifest, `"sliding_window_size":5`, `"sliding_window_size":7`, 1)
	if _, _, err := l.AddOwn([]byte(changed), second, func(string) bool { return true }, nil); err == nil || !strings.Contains(err.Error(), "goes on listening") {
		t.Fatalf("a replacement the slot would not load: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.tflite")); !bytes.Equal(b, first) {
		t.Error("the model sent before was not put back")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.json")); !bytes.Equal(b, manifestWas) {
		t.Error("the manifest sent before was not put back")
	}
	if m, ok := Find(l.Ours(), "hey_computer"); !ok || m.Config.SlidingWindowSize != 5 {
		t.Errorf("the library has %+v, want the one sent before", m)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("the directory holds %d files, want the model and its manifest", len(entries))
	}
}

// A stock word a slot listens for is replaced in place too, and one put back after the slot would not
// load the replacement is the stock word again, with no marker keeping boot.sh from copying it back.
func TestAStockWordListenedForIsReplacedOrPutBack(t *testing.T) {
	dir := t.TempDir()
	stockBytes := realModel(t)
	installStock(t, dir, "", "hey_jarvis", "Hey Jarvis", stockBytes)
	l := NewLibrary(dir)
	up := append(bytes.Clone(stockBytes), make([]byte, 32)...)
	manifest := []byte(`{"type":"micro","wake_word":"Hey Jarvis","micro":{}}`)
	listening := func(id string) bool { return id == "hey_jarvis" }

	swapping(l, false)
	if _, _, err := l.AddOwn(manifest, up, listening, nil); err == nil {
		t.Fatal("a replacement the slot would not load was reported kept")
	}
	if m, ok := Find(l.Ours(), "hey_jarvis"); !ok || !m.FromImage || m.Uploaded {
		t.Errorf("after putting back: %+v, want the stock word", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); !os.IsNotExist(err) {
		t.Errorf("a removal marker was left for the stock word put back: %v", err)
	}

	swapping(l, true)
	if _, did, err := l.AddOwn(manifest, up, listening, nil); err != nil || did != Replaced {
		t.Fatalf("replacing the stock word listened for = %v, %v", did, err)
	}
	if m, ok := Find(l.Ours(), "hey_jarvis"); !ok || !m.Uploaded {
		t.Errorf("after replacing: %+v, want the one sent", m)
	}
}

// A replacement that cannot be put back says so, and a replaced stock word keeps its removal marker
// while the model on disk is not the stock word, so boot.sh does not copy the stock word over it.
func TestAReplacementThatCannotBePutBackSaysSo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := t.TempDir()
	stockBytes := realModel(t)
	installStock(t, dir, "", "hey_jarvis", "Hey Jarvis", stockBytes)
	l := NewLibrary(dir)
	up := append(bytes.Clone(stockBytes), make([]byte, 32)...)
	l.SetSwap(func(replace func() (string, func() error)) error {
		_, undo := replace()
		// The directory goes read-only before the old files can go back.
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o755)
		if err := undo(); err != nil {
			return UndoFailed(err)
		}
		return ErrKeptOld
	})
	_, _, err := l.AddOwn([]byte(`{"type":"micro","wake_word":"Hey Jarvis","micro":{}}`), up, func(string) bool { return true }, nil)
	if err == nil || errors.Is(err, ErrKeptOld) || !strings.Contains(err.Error(), "putting back") {
		t.Fatalf("a replacement that could not be put back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); err != nil {
		t.Errorf("the removal marker went with the stock word not back: %v", err)
	}
}

// The same files sent again are Unchanged: nothing is written and no slot is loaded again, in a stock
// word's place too once it has been replaced. Two sent at the same moment are one write: each call
// says what it did itself, so only one of them is a change.
func TestTheSameFilesSentAgainAreUnchanged(t *testing.T) {
	dir := t.TempDir()
	stockBytes := realModel(t)
	installStock(t, dir, "", "hey_jarvis", "Hey Jarvis", stockBytes)
	l := NewLibrary(dir)
	named := swapping(l, true)
	listening := func(string) bool { return true }

	up := append(bytes.Clone(stockBytes), make([]byte, 32)...)
	jarvis := []byte(`{"type":"micro","wake_word":"Hey Jarvis","micro":{}}`)
	if _, did, err := l.AddOwn(jarvis, up, listening, nil); err != nil || did != Replaced {
		t.Fatalf("replacing the stock word = %v, %v", did, err)
	}
	before, _ := os.Stat(filepath.Join(dir, "hey_jarvis.tflite"))
	version := l.Version()
	if _, did, err := l.AddOwn(jarvis, up, listening, nil); err != nil || did != Unchanged {
		t.Errorf("the same files in the stock word's place again = %v, %v", did, err)
	}
	after, _ := os.Stat(filepath.Join(dir, "hey_jarvis.tflite"))
	if len(*named) != 1 || l.Version() != version || !os.SameFile(before, after) {
		t.Errorf("swapped %v, version %d→%d, same file %v; want nothing done", *named, version, l.Version(), os.SameFile(before, after))
	}

	var wg sync.WaitGroup
	dids := make([]Outcome, 2)
	for i := range dids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, dids[i], _ = l.AddOwn([]byte(goodManifest), stockBytes, listening, nil)
		}()
	}
	wg.Wait()
	slices.Sort(dids)
	if dids[0] != Unchanged || dids[1] != Added {
		t.Errorf("two of the same sent at once = %v, want one Added and one Unchanged", dids)
	}
}

// The stop word, the hang-up word and the command words keep the model they loaded, so a model one of
// them uses is still refused, Swap or not.
func TestAModelAFixedWordUsesIsNotReplaced(t *testing.T) {
	l := NewLibrary(t.TempDir())
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), nil, nil); err != nil {
		t.Fatal(err)
	}
	named := swapping(l, true)
	fixed := func(id string) bool { return id == "hey_computer" }
	if _, _, err := l.AddOwn([]byte(goodManifest), realModel(t), fixed, fixed); !errors.Is(err, ErrFixedWord) {
		t.Errorf("replaced the stop word's model: %v", err)
	}
	if len(*named) != 0 {
		t.Errorf("swapped %v for a refused replacement", *named)
	}
}

// The model goes in before its manifest, and a replacement whose manifest will not go in puts the
// model before it back: what was sent before stays as it was, model and manifest.
func TestAFailedReplacementLeavesTheOneBefore(t *testing.T) {
	dir := t.TempDir()
	l := NewLibrary(dir)
	first := realModel(t)
	if _, _, err := l.AddOwn([]byte(goodManifest), first, nil, nil); err != nil {
		t.Fatal(err)
	}
	manifestWas, _ := os.ReadFile(filepath.Join(dir, "hey_computer.json"))

	var order []string
	was := rename
	rename = func(from, to string) error {
		order = append(order, filepath.Ext(to))
		if filepath.Ext(to) == ".json" {
			return errors.New("disk full")
		}
		return was(from, to)
	}
	t.Cleanup(func() { rename = was })

	second := append(bytes.Clone(first), make([]byte, 64)...) // still a model, a different file
	changed := strings.Replace(goodManifest, `"sliding_window_size":5`, `"sliding_window_size":7`, 1)
	if _, _, err := l.AddOwn([]byte(changed), second, nil, nil); err == nil {
		t.Fatal("a replacement whose manifest did not go in was reported kept")
	}
	if strings.Join(order, " ") != ".tflite .json" {
		t.Errorf("moved into place in the order %v, want the model first", order)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.tflite")); !bytes.Equal(b, first) {
		t.Error("the model sent before was not put back")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.json")); !bytes.Equal(b, manifestWas) {
		t.Error("the manifest sent before changed")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("the directory holds %d files, want the model and its manifest", len(entries))
	}

	// A new model whose manifest does not go in leaves nothing behind at all.
	other := strings.Replace(goodManifest, "Hey Computer", "Hey Device", 1)
	if _, _, err := l.AddOwn([]byte(other), first, nil, nil); err == nil {
		t.Fatal("a model whose manifest did not go in was reported kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_device.tflite")); err == nil {
		t.Error("a model with no manifest was left behind")
	}
}

// installStock puts a stand-in for an image stock word into dstDir (and stockDir when non-empty),
// registering its sha256 in shipped for the length of the test.
func installStock(t *testing.T, dstDir, stockDir, id, phrase string, data []byte) {
	t.Helper()
	t.Cleanup(RegisterShippedForTests(data))
	man := fmt.Sprintf(`{"type":"micro","wake_word":%q,"model":%q,"trained_languages":["en"]}`, phrase, id+".tflite")
	for _, d := range []string{dstDir, stockDir} {
		if d == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(d, id+".tflite"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, id+".json"), []byte(man), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A stock wake word can be removed unless in use, leaving a <id>.removed marker so boot.sh skips it;
// RestoreStock clears the markers and copies missing stock words back from ImageDir without touching
// uploaded replacements.
func TestRemoveAndRestoreStockWakeWord(t *testing.T) {
	dir := t.TempDir()
	stockDir := t.TempDir()
	wasImageDir := ImageDir
	ImageDir = stockDir
	t.Cleanup(func() { ImageDir = wasImageDir })

	alexaBytes := []byte("stock alexa bytes")
	jarvisBytes := []byte("stock hey_jarvis bytes")
	installStock(t, dir, stockDir, "alexa", "Alexa", alexaBytes)
	installStock(t, dir, stockDir, "hey_jarvis", "Hey Jarvis", jarvisBytes)
	put(t, dir, "ha_word", `{"wake_word":"HA Word","techo5_home_assistant":true}`, 80)

	l := NewLibrary(dir)
	if l.HasMissingStock() {
		t.Fatal("HasMissingStock is true when every stock word is present")
	}

	// Refused while a slot, stop/volume/hang-up word or an in-flight selection uses it.
	if err := l.RemoveStock("alexa", func(id string) bool { return id == "alexa" }); !errors.Is(err, ErrListening) {
		t.Errorf("removed stock word while listening: %v", err)
	}
	l.Ensure([]string{"alexa"})
	if err := l.RemoveStock("alexa", nil); !errors.Is(err, ErrListening) {
		t.Errorf("removed stock word while selecting: %v", err)
	}
	l.Loaded(nil)

	// Non-stock words and path names are refused.
	for _, id := range []string{"ha_word", "", "../alexa", "missing"} {
		if err := l.RemoveStock(id, nil); err == nil {
			t.Errorf("RemoveStock(%q) succeeded", id)
		}
	}

	if err := l.RemoveStock("alexa", nil); err != nil {
		t.Fatalf("RemoveStock(alexa): %v", err)
	}
	if _, ok := Find(l.Ours(), "alexa"); ok {
		t.Error("alexa still listed after RemoveStock")
	}
	if _, err := os.Stat(filepath.Join(dir, "alexa.tflite")); !os.IsNotExist(err) {
		t.Error("alexa.tflite still on disk")
	}
	if _, err := os.Stat(filepath.Join(dir, "alexa.json")); !os.IsNotExist(err) {
		t.Error("alexa.json still on disk")
	}
	if _, err := os.Stat(filepath.Join(dir, "alexa.removed")); err != nil {
		t.Errorf("alexa.removed marker missing: %v", err)
	}
	if !l.HasMissingStock() {
		t.Error("HasMissingStock is false after removing a stock word")
	}

	// Replace hey_jarvis with an upload, then restore stock words: alexa comes back, uploaded hey_jarvis stays.
	upBytes := realModel(t)
	if _, _, err := l.AddOwn([]byte(`{"type":"micro","wake_word":"Hey Jarvis","micro":{}}`), upBytes, nil, nil); err != nil {
		t.Fatalf("replacing hey_jarvis: %v", err)
	}
	copied, err := l.RestoreStock()
	if err != nil {
		t.Fatalf("RestoreStock: %v", err)
	}
	if copied != 1 {
		t.Errorf("RestoreStock copied %d, want 1 (alexa only)", copied)
	}
	if _, err := os.Stat(filepath.Join(dir, "alexa.removed")); !os.IsNotExist(err) {
		t.Error("alexa.removed marker survived RestoreStock")
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); !os.IsNotExist(err) {
		t.Error("hey_jarvis.removed marker survived RestoreStock")
	}
	gotAlexa, ok := Find(l.Ours(), "alexa")
	if !ok || !gotAlexa.FromImage || gotAlexa.Uploaded {
		t.Errorf("restored alexa = (%+v, %v), want FromImage", gotAlexa, ok)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "alexa.tflite")); !bytes.Equal(b, alexaBytes) {
		t.Error("restored alexa bytes differ from stock")
	}
	gotJarvis, ok := Find(l.Ours(), "hey_jarvis")
	if !ok || !gotJarvis.Uploaded || gotJarvis.FromImage {
		t.Errorf("hey_jarvis after RestoreStock = (%+v, %v), want Uploaded untouched", gotJarvis, ok)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_jarvis.tflite")); !bytes.Equal(b, upBytes) {
		t.Error("RestoreStock overwrote uploaded hey_jarvis")
	}
	if l.HasMissingStock() {
		t.Error("HasMissingStock is still true after RestoreStock")
	}
}

// Uploading a phrase whose id matches a stock word replaces it under the same id and leaves a
// <id>.removed marker; removing that upload clears the marker and copies the stock word back.
func TestReplaceStockWakeWordAndRestoreOnRemove(t *testing.T) {
	dir := t.TempDir()
	stockDir := t.TempDir()
	wasImageDir := ImageDir
	ImageDir = stockDir
	t.Cleanup(func() { ImageDir = wasImageDir })

	jarvisBytes := []byte("stock hey_jarvis bytes")
	installStock(t, dir, stockDir, "hey_jarvis", "Hey Jarvis", jarvisBytes)

	l := NewLibrary(dir)
	upManifest := []byte(`{"type":"micro","wake_word":"Hey Jarvis","micro":{"sliding_window_size":5,"feature_step_size":10}}`)
	upBytes := realModel(t)

	// In-use guard applies when replacing a stock word too.
	if _, _, err := l.AddOwn(upManifest, upBytes, func(id string) bool { return id == "hey_jarvis" }, nil); err == nil || !strings.Contains(err.Error(), "listening") {
		t.Errorf("replaced stock word while in use: %v", err)
	}

	m, _, err := l.AddOwn(upManifest, upBytes, nil, nil)
	if err != nil {
		t.Fatalf("AddOwn replacing stock word: %v", err)
	}
	if m.ID != "hey_jarvis" || !m.Uploaded || m.FromImage {
		t.Errorf("replaced model = %+v, want id hey_jarvis Uploaded=true FromImage=false", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); err != nil {
		t.Errorf("hey_jarvis.removed marker missing after replace: %v", err)
	}
	if l.HasMissingStock() {
		t.Error("HasMissingStock is true when stock word was replaced rather than removed")
	}
	if gone, _ := l.Purge(nil); gone != 0 {
		t.Errorf("Purge deleted %d models, want 0", gone)
	}

	// Removing the replacement clears the marker and restores the stock word from ImageDir.
	if err := l.RemoveOwn("hey_jarvis", nil); err != nil {
		t.Fatalf("RemoveOwn on stock replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); !os.IsNotExist(err) {
		t.Error("hey_jarvis.removed survived RemoveOwn")
	}
	restored, ok := Find(l.Ours(), "hey_jarvis")
	if !ok || !restored.FromImage || restored.Uploaded {
		t.Errorf("after removing replacement: (%+v, %v), want stock word back", restored, ok)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_jarvis.tflite")); !bytes.Equal(b, jarvisBytes) {
		t.Error("restored hey_jarvis bytes do not match stock")
	}
}

// On builds with no image copy directory (the Panel build), only the marker and listing sides apply:
// removing writes the marker, replacing writes it, removing a replacement clears it, and RestoreStock
// clears markers cleanly without failing.
func TestStockWordsWithoutImageDir(t *testing.T) {
	dir := t.TempDir()
	wasImageDir := ImageDir
	ImageDir = ""
	t.Cleanup(func() { ImageDir = wasImageDir })

	installStock(t, dir, "", "alexa", "Alexa", []byte("panel alexa bytes"))
	installStock(t, dir, "", "hey_jarvis", "Hey Jarvis", []byte("panel jarvis bytes"))

	l := NewLibrary(dir)
	if !appRestoresStock {
		// A Fire OS daemon: nothing could put the word back, so it is not removable.
		if err := l.RemoveStock("alexa", nil); err == nil {
			t.Fatal("RemoveStock took a stock word nothing can put back")
		}
		if _, err := os.Stat(filepath.Join(dir, "alexa.tflite")); err != nil {
			t.Errorf("alexa.tflite gone after a refused remove: %v", err)
		}
		return
	}
	if err := l.RemoveStock("alexa", nil); err != nil {
		t.Fatalf("RemoveStock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alexa.removed")); err != nil {
		t.Errorf("alexa.removed missing: %v", err)
	}
	if !l.HasMissingStock() {
		t.Error("HasMissingStock false after RemoveStock")
	}

	if _, _, err := l.AddOwn([]byte(`{"type":"micro","wake_word":"Hey Jarvis","micro":{}}`), realModel(t), nil, nil); err != nil {
		t.Fatalf("AddOwn replacing hey_jarvis: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); err != nil {
		t.Errorf("hey_jarvis.removed missing: %v", err)
	}
	if err := l.RemoveOwn("hey_jarvis", nil); err != nil {
		t.Fatalf("RemoveOwn: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hey_jarvis.removed")); !os.IsNotExist(err) {
		t.Error("hey_jarvis.removed survived RemoveOwn")
	}

	copied, err := l.RestoreStock()
	if err != nil || copied != 0 {
		t.Errorf("RestoreStock = (%d, %v), want (0, nil)", copied, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alexa.removed")); !os.IsNotExist(err) {
		t.Error("alexa.removed survived RestoreStock")
	}
	if l.HasMissingStock() {
		t.Error("HasMissingStock still true after RestoreStock")
	}
}

// AddOwnIf asks before it writes files that differ from what is kept, and writes nothing when told no;
// the same files sent again never ask.
func TestAddOwnIfAsksBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	l := NewLibrary(dir)
	first := realModel(t)
	asked := 0
	no := func() bool { asked++; return false }
	yes := func() bool { asked++; return true }

	if _, _, err := l.AddOwnIf([]byte(goodManifest), first, nil, nil, no); !errors.Is(err, ErrNotNow) {
		t.Fatalf("a new word told no = %v; want ErrNotNow", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 || asked != 1 {
		t.Fatalf("told no, %d files written, asked %d times", len(entries), asked)
	}
	if _, did, err := l.AddOwnIf([]byte(goodManifest), first, nil, nil, yes); err != nil || did != Added || asked != 2 {
		t.Fatalf("told yes = %v, %v, asked %d times", did, err, asked)
	}
	if _, did, err := l.AddOwnIf([]byte(goodManifest), first, nil, nil, no); err != nil || did != Unchanged || asked != 2 {
		t.Errorf("the same files again = %v, %v, asked %d times; want unchanged without asking", did, err, asked)
	}
	second := append(bytes.Clone(first), make([]byte, 64)...)
	if _, _, err := l.AddOwnIf([]byte(goodManifest), second, nil, nil, no); !errors.Is(err, ErrNotNow) {
		t.Errorf("a changed model told no = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "hey_computer.tflite")); !bytes.Equal(b, first) {
		t.Error("the change told no was written")
	}
}
