package wake

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zserge/microwakeword"
	"golang.org/x/text/unicode/norm"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
	"github.com/HuskerMinion/techo5/echod/internal/lib/tflite"
	"github.com/HuskerMinion/techo5/echod/internal/lib/unseen"
)

// Wake words of the owner's own, sent from the setup page: a microWakeWord model and the .json that
// describes it, kept in the model directory beside the ones the image carries and the ones Home
// Assistant handed over, and offered to Home Assistant with them.
//
// Both files come from a browser, so neither is trusted. The id they are kept under is made here from
// the phrase, never from a file name; the manifest is read for the few fields the engine uses and
// written again rather than kept as sent; and the model has to load and run in the engine before it is
// put where the engine will find it. Models sent this way and stock words the image carried can be
// removed from the page; Home Assistant's are cache that Purge looks after.

const (
	// MaxOwnModel is the most a model sent from the page may be. The published microWakeWord models
	// are 50 to 60 KB; this leaves room for a bigger one trained at home and none for anything else.
	MaxOwnModel = 1 << 20

	// MaxOwnManifest is the most its .json may be. A real one is a few hundred bytes.
	MaxOwnManifest = 16 << 10

	// MaxOwnModels is how many the page keeps. Each is a choice in a list somebody scrolls through,
	// and all of them are on a small disk.
	MaxOwnModels = 20

	// maxPhrase is the longest phrase taken, in characters: what Home Assistant shows in its picker.
	maxPhrase = 60

	// maxID is the longest id made from a phrase.
	maxID = 40

	// featureDims is the width of a microWakeWord model's input, [1, frames, 40]: one feature frame of
	// the audio frontend per row.
	featureDims = 40
)

// ownManifest is what the page reads of a sent .json. The model's own name in it is left out on
// purpose: the file is kept under the id, whatever the manifest called it.
type ownManifest struct {
	Type             string   `json:"type"`
	WakeWord         string   `json:"wake_word"`
	TrainedLanguages []string `json:"trained_languages"`
	Micro            *struct {
		SlidingWindowSize int `json:"sliding_window_size"`
		FeatureStepSize   int `json:"feature_step_size"`
	} `json:"micro"`
}

// CheckOwn reads a manifest and a model sent from the page and reports the id, phrase and languages
// they would be kept as, or what is wrong with them. Nothing is written.
func CheckOwn(manifestJSON, model []byte) (Model, error) {
	if len(manifestJSON) > MaxOwnManifest {
		return Model{}, fmt.Errorf("the .json is bigger than a wake word's description is; the most is %d KB", MaxOwnManifest>>10)
	}
	if len(model) > MaxOwnModel {
		return Model{}, fmt.Errorf("the .tflite is bigger than a microWakeWord model is; the most is %d KB", MaxOwnModel>>10)
	}

	var man ownManifest
	dec := json.NewDecoder(bytes.NewReader(manifestJSON))
	if err := dec.Decode(&man); err != nil {
		return Model{}, fmt.Errorf("the .json could not be read: %v", err)
	}
	if man.Type != "micro" {
		return Model{}, errors.New(`the .json is not a microWakeWord model's: it has to say "type": "micro"`)
	}
	if man.Micro == nil {
		return Model{}, errors.New(`the .json has no "micro" section, which says how the model is run`)
	}

	phrase := strings.TrimSpace(man.WakeWord)
	switch {
	case phrase == "":
		return Model{}, errors.New(`the .json has no "wake_word", the phrase to say`)
	case !utf8.ValidString(phrase) || utf8.RuneCountInString(phrase) > maxPhrase:
		return Model{}, fmt.Errorf("the wake word's phrase has to be at most %d characters", maxPhrase)
	case strings.IndexFunc(phrase, unicode.IsControl) >= 0:
		return Model{}, errors.New("the wake word's phrase has a control character in it")
	case strings.IndexFunc(phrase, unseen.Rune) >= 0:
		// Home Assistant shows the phrase in its picker, where a character that turns the text's
		// direction or takes no room makes it read as something other than what it is.
		return Model{}, errors.New("the wake word's phrase has a text-direction or invisible character in it")
	}

	langs := man.TrainedLanguages
	if len(langs) == 0 {
		langs = []string{"en"}
	}
	if len(langs) > 20 {
		return Model{}, errors.New("the .json lists more languages than a model is trained on")
	}
	for _, l := range langs {
		if !languageTag(l) {
			return Model{}, fmt.Errorf("%q in trained_languages is not a language tag", l)
		}
	}

	step, window := man.Micro.FeatureStepSize, man.Micro.SlidingWindowSize
	if step == 0 {
		step = FeatureStep
	}
	if window == 0 {
		window = WindowSize
	}
	if step != 10 && step != 20 {
		return Model{}, fmt.Errorf("feature_step_size %d is not one the engine runs: 10 or 20", step)
	}
	if window < 1 || window > 100 {
		return Model{}, fmt.Errorf("sliding_window_size %d is out of range: 1 to 100", window)
	}

	id := OwnID(phrase)
	if reservedID(id) {
		return Model{}, fmt.Errorf("the wake word id %q starts with %q or %q, which are reserved for add-ons and the vendor engine", id, AddonPrefix, VendorPrefix)
	}

	if _, err := microInput(model); err != nil {
		return Model{}, err
	}

	return Model{
		ID:        id,
		Phrase:    phrase,
		Languages: slices.Clone(langs),
		Kind:      KindMicroWakeWord,
		Uploaded:  true,
		Config: microwakeword.Config{
			SlidingWindowSize: window,
			FeaturesStepMs:    step,
		},
	}, nil
}

// The limits of a microWakeWord model, past which a file is refused before the engine reads it. The
// engine (github.com/zserge/microwakeword) allocates every tensor, in both subgraphs, at the size the
// file states, and runs whatever operators the file lists: it was written for the published models,
// not for a file made to make it fall over. The published models have two subgraphs, under 100
// operators, no dimension over a few hundred and well under a megabyte of tensors all told; these
// leave room for a bigger one trained at home and none for a file that would run the daemon out of
// memory, which is fatal rather than a panic anything can recover. The elements and bytes are what
// bound the memory; a single dimension may be long (a trainer's wider window makes one of 4736,
// #267) as long as the tensor stays within them.
const (
	microMaxSubgraphs = 2
	microMaxRank      = 8
	microMaxDim       = 1 << 16
	microMaxElements  = 1 << 20
	microMaxBytes     = 4 << 20
	microMaxOperators = 256

	// MaxMicroFile is the most a microWakeWord model on disk may be, from wherever it came.
	MaxMicroFile = 4 << 20
)

// microOps is every operator the engine runs: every one the published models use, ADD,
// AVERAGE_POOL_2D and MAX_POOL_2D, which models trained with residual connections or pooling use
// (#190), and MUL, which a model averaged from several uses (wakesmith's combined models, #768). Anything else the engine would refuse at the first inference; refusing it here says so at
// once.
var microOps = map[tflite.Op]bool{
	tflite.OpCallOnce: true, tflite.OpVarHandle: true, tflite.OpReadVariable: true,
	tflite.OpAssignVariable: true, tflite.OpReshape: true, tflite.OpConcatenation: true,
	tflite.OpStridedSlice: true, tflite.OpConv2D: true, tflite.OpDepthwiseConv: true,
	tflite.OpFullyConnected: true, tflite.OpLogistic: true, tflite.OpQuantize: true,
	tflite.OpSplitV: true, tflite.OpAdd: true, tflite.OpAveragePool2D: true, tflite.OpMaxPool2D: true,
	tflite.OpMul: true,
}

// microInput checks that a model reads as a microWakeWord model the engine can be trusted with, and
// reports how many feature frames it takes at a time. The engine's own loader takes the file on
// trust, so everything it would size or index from is checked here before it ever sees the file.
func microInput(model []byte) (frames int, err error) {
	if len(model) < 8 || string(model[4:8]) != "TFL3" {
		return 0, errors.New("the .tflite is not a TensorFlow Lite model")
	}
	m, err := tflite.Parse(model)
	if err != nil {
		return 0, errors.New("the .tflite is damaged: it could not be read")
	}
	if len(m.Subgraphs) == 0 {
		return 0, errors.New("the .tflite has nothing in it to run")
	}
	g := m.Subgraphs[0]
	if len(g.Inputs) != 1 || g.Inputs[0] < 0 || g.Inputs[0] >= len(g.Tensors) || len(g.Outputs) == 0 {
		return 0, errors.New("the .tflite is not a microWakeWord model: its inputs are not one")
	}
	shape := g.Tensors[g.Inputs[0]].Shape
	if len(shape) == 3 && shape[2] == 96 {
		return 0, errors.New("the .tflite is an openWakeWord model; this takes microWakeWord models")
	}
	if len(shape) != 3 || shape[0] != 1 || shape[1] < 1 || shape[1] > 100 || shape[2] != featureDims {
		return 0, fmt.Errorf("the .tflite is not a microWakeWord model: its input is %v, not [1, frames, %d]", shape, featureDims)
	}
	if err := microGraph(m, len(model)); err != nil {
		return 0, fmt.Errorf("the .tflite is not a microWakeWord model the engine can run: %v", err)
	}
	return shape[1], nil
}

// microGraph walks every subgraph, tensor, operator and buffer of a parsed model and holds them to
// the limits above. size is the file's length.
func microGraph(m *tflite.Model, size int) error {
	if len(m.Subgraphs) > microMaxSubgraphs {
		return fmt.Errorf("it has %d subgraphs; the most is %d", len(m.Subgraphs), microMaxSubgraphs)
	}

	var data int
	for i, n := range m.BufferSizes() {
		if n < 0 || n > size-data {
			return fmt.Errorf("buffer %d holds more than the file does", i)
		}
		data += n
	}

	var bytes, ops int
	for gi, g := range m.Subgraphs {
		for i, t := range g.Tensors {
			if len(t.Shape) > microMaxRank {
				return fmt.Errorf("tensor %d has %d dimensions", i, len(t.Shape))
			}
			n := 1
			for _, d := range t.Shape {
				if d < 0 || d > microMaxDim {
					return fmt.Errorf("tensor %d has a dimension of %d; the most is %d", i, d, microMaxDim)
				}
				// Checked before multiplying, so it cannot overflow an int on the 32-bit boards.
				if d > 0 && n > microMaxElements/d {
					return fmt.Errorf("tensor %d has more than %d elements", i, microMaxElements)
				}
				n *= d
				if n > microMaxElements {
					return fmt.Errorf("tensor %d has more than %d elements", i, microMaxElements)
				}
			}
			bytes += max(n, 1) * elemSize(t.Type)
			if bytes > microMaxBytes {
				return fmt.Errorf("its tensors take more than %d MB", microMaxBytes>>20)
			}
		}

		for _, io := range [][]int{g.Inputs, g.Outputs} {
			if err := tensorRefs(io, len(g.Tensors)); err != nil {
				return err
			}
		}
		for i, o := range g.Ops {
			ops++
			if ops > microMaxOperators {
				return fmt.Errorf("it has more than %d operators", microMaxOperators)
			}
			if !microOps[o.Op] {
				// The operation first, by name: its place in the graph (i) means nothing to the
				// person adding the model (#190).
				return fmt.Errorf("it uses %s, which this device's microWakeWord engine does not run "+
					"(operator %d); some models made for ESPHome need it", o.Op, i)
			}
			// CALL_ONCE runs another subgraph to set up the first. Anywhere else, or pointed back at
			// the first, it would call itself without end.
			if o.Op == tflite.OpCallOnce && (gi != 0 || o.InitSubgraph() <= 0 || o.InitSubgraph() >= len(m.Subgraphs)) {
				return fmt.Errorf("operator %d calls subgraph %d from subgraph %d", i, o.InitSubgraph(), gi)
			}
			for _, io := range [][]int{o.Inputs, o.Outputs} {
				if err := tensorRefs(io, len(g.Tensors)); err != nil {
					return fmt.Errorf("operator %d: %v", i, err)
				}
			}
		}
	}
	return nil
}

// tensorRefs checks a list of tensor indices against the table they index; -1 is an input left out.
func tensorRefs(refs []int, n int) error {
	for _, r := range refs {
		if r < -1 || r >= n {
			return fmt.Errorf("tensor %d is not in a table of %d", r, n)
		}
	}
	return nil
}

// elemSize is what the engine allocates per element of a tensor of type t.
func elemSize(t tflite.TensorType) int {
	switch t {
	case tflite.Int64:
		return 8
	case tflite.Float32, tflite.Int32:
		return 4
	case 1, 7: // float16, int16
		return 2
	}
	return 1
}

// CheckMicro holds a microWakeWord model on disk to the same checks a model sent from the setup page
// is held to, wherever it came from: the image, Home Assistant or the page. It runs before the engine
// loads anything, so a model that would take the daemon down is refused rather than loaded.
func CheckMicro(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	model, err := io.ReadAll(io.LimitReader(f, MaxMicroFile+1))
	if err != nil {
		return err
	}
	if len(model) > MaxMicroFile {
		return fmt.Errorf("the .tflite is bigger than %d MB", MaxMicroFile>>20)
	}
	_, err = microInput(model)
	return err
}

// runs loads the model at path in the engine and feeds it one window of silence, which is what the
// engine will do with it a moment after it is chosen. A model the engine cannot load or run is turned
// away now, with a reason, rather than leaving a slot deaf later with only the log to say why.
func runs(path string, cfg microwakeword.Config, frames int) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the engine could not run the .tflite: %v", r)
		}
	}()
	cfg.ModelPath = path
	det, err := microwakeword.NewDetector(cfg)
	if err != nil {
		return fmt.Errorf("the engine could not load the .tflite: %v", err)
	}
	silence := make([][]int8, frames)
	for i := range silence {
		silence[i] = make([]int8, featureDims)
	}
	det.ProcessFeatures(silence)
	// A model the engine loads but cannot run (an operator's check fails) would score nothing ever after.
	if err := det.Err(); err != nil {
		return fmt.Errorf("the engine could not run the .tflite: %v", err)
	}
	return nil
}

// languageTag is a plausible BCP-47 tag: letters, digits and hyphens, short.
func languageTag(s string) bool {
	if s == "" || len(s) > 16 {
		return false
	}
	for _, r := range s {
		if !(r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// OwnID is the id a model with this phrase is kept under: the phrase in lower case, with anything that
// is not a letter or digit as an underscore, as the published models are named ("Hey Jarvis" is
// hey_jarvis). An accented letter is the plain one ("Ça va" is ca_va), so the id is plain ASCII and
// still reads as the phrase. A phrase with no such letters at all, in another script say, is kept as
// own_ and a number made from the phrase, so it still has a name and the same phrase always has the
// same one.
func OwnID(phrase string) string {
	var b strings.Builder
	under := false
	// Decomposed, an accented letter is the plain letter and its accents, which are dropped; NFKD also
	// makes plain letters of ligatures and full-width forms.
	for _, r := range norm.NFKD.String(strings.ToLower(phrase)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		plain := string(r)
		if f, ok := folds[r]; ok {
			plain = f
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || folds[r] != "" {
			b.WriteString(plain)
			under = false
			continue
		}
		if !under && b.Len() > 0 {
			b.WriteByte('_')
			under = true
		}
	}
	id := strings.TrimRight(b.String(), "_")
	if len(id) > maxID {
		id = strings.TrimRight(id[:maxID], "_")
	}
	if id == "" {
		var h uint32 = 2166136261 // FNV-1a
		for _, c := range []byte(phrase) {
			h = (h ^ uint32(c)) * 16777619
		}
		id = fmt.Sprintf("own_%08x", h)
	}
	return id
}

// folds are the Latin letters that do not decompose into a plain one and accents, as they are usually
// written in plain letters.
var folds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'đ': "d", 'ð': "d", 'þ': "th", 'ł': "l", 'ı': "i",
}

// AddOwn keeps a model sent from the page (or the remote API) and its manifest, and reports the model
// as the device now has it and what was done (Outcome). The same phrase sent again replaces the one sent
// before, and a phrase matching a stock word the image carried replaces that stock word under the same
// id (leaving a <id>.removed marker so boot.sh's copy-back skips it). A phrase whose id is already taken
// by a model from Home Assistant is refused.
//
// A model a wake word slot is listening for is replaced too, through the library's Swap (SetSwap): the
// files are written with no selection loading at the same time, the slots running the id load the new
// model, and if they will not, the old files are put back and loaded again, so the device goes on
// listening for the word it had; what Swap reports is what AddOwn fails with when that is not so. The
// same files sent again write nothing and load nothing. Somebody who trains their own word again every day would otherwise
// have to choose another word in Home Assistant, send the new model and choose theirs back, on every
// device. With no Swap (a test, a tool) a model a slot is listening for is refused, as the engine would
// go on running the old one.
//
// listening is whether any slot is listening for the id (RemoveOwn says how that is known); fixed is
// whether the stop word, the hang-up word or a command word is. Those load in slots of their own that
// keep the model they have, so a model one of them uses is still refused: it is a word somebody chose
// for that, rarely retrained, and choosing another for it a moment is no daily chore.
func (l *Library) AddOwn(manifestJSON, model []byte, listening, fixed func(id string) bool) (Model, Outcome, error) {
	return l.AddOwnIf(manifestJSON, model, listening, fixed, nil)
}

// ErrNotNow is what AddOwnIf fails with when write said no: nothing was written.
var ErrNotNow = errors.New("the wake word was not written: too many changed wake words were sent lately")

// AddOwnIf is AddOwn, but asks write, under the same lock, once it knows the files differ from what is
// kept and before anything is written: when write answers false, nothing is written and it fails with
// ErrNotNow. The same files sent again never ask it. A nil write always writes.
func (l *Library) AddOwnIf(manifestJSON, model []byte, listening, fixed func(id string) bool, write func() bool) (Model, Outcome, error) {
	m, err := CheckOwn(manifestJSON, model)
	if err != nil {
		return Model{}, Unchanged, err
	}
	frames, _ := microInput(model) // checked above
	if !safename.OK(m.ID) {
		return Model{}, Unchanged, fmt.Errorf("%q is not a name a model can be kept under", m.ID) // cannot happen: OwnID makes plain names
	}

	swap := l.swapper()
	if swap == nil {
		got, did, _, err := l.keepOwn(m, model, frames, listening, fixed, false, write)
		return got, did, err
	}
	var (
		got Model
		did Outcome
	)
	serr := swap(func() (string, func() error) {
		var undo func() error
		got, did, undo, err = l.keepOwn(m, model, frames, listening, fixed, true, write)
		if err != nil || did != Replaced {
			return "", nil
		}
		return m.ID, undo
	})
	if err != nil {
		return Model{}, Unchanged, err
	}
	if serr != nil {
		return Model{}, Unchanged, serr
	}
	return got, did, nil
}

// What a swap that did not take the new model fails with (Swapper), each saying what the device is
// listening for now: the reply goes to somebody who cannot see the slot.
var (
	// ErrKeptOld is the new model refused, and the one sent before back and listening.
	ErrKeptOld = errors.New("the device could not load the new model, so it goes on listening for the one sent before")

	// ErrNeitherLoads is the new model refused, and the one sent before put back on disk but refused
	// too: that word's slot is off.
	ErrNeitherLoads = errors.New("the device could not load the new model, nor the one sent before when it was put back; that wake word is off until a wake word is chosen again in Home Assistant")
)

// UndoFailed is the new model refused, and putting the one sent before back failed with err: that
// word's slot is off, and what is on disk is said in err.
func UndoFailed(err error) error {
	return fmt.Errorf("the device could not load the new model, and putting back the one sent before failed (%v); that wake word is off until a wake word is chosen again in Home Assistant", err)
}

// Outcome is what AddOwn did with a model sent, as that one call saw it under muOwn: another call
// changing the library at the same moment does not make this one's look like a change.
type Outcome int

const (
	// Unchanged is the same model and manifest already kept under the id: nothing was written, and
	// nothing needs loading or telling.
	Unchanged Outcome = iota
	// Added is a model kept under an id the device did not have.
	Added
	// Replaced is a model kept in the place of one under the same id.
	Replaced
)

// ErrFixedWord is what replacing a model the stop word, the hang-up word or a command word uses fails
// with (AddOwn).
var ErrFixedWord = errors.New("the device uses the wake word this replaces as its stop word, hang-up word or a command word; choose another for that first, then send it again")

// Swapper runs replace with no load of the wake words at the same time. replace writes a model sent
// from the page and names the id it replaced, with a function that puts the old one back, or no id
// when it replaced nothing; the slots running that id then load it again. It reports nil when they
// took the new model (or none runs it), and otherwise ErrKeptOld, ErrNeitherLoads or UndoFailed,
// whichever is true once it has tried undo and loading the old one again.
type Swapper func(replace func() (id string, undo func() error)) error

// SetSwap is detection saying how a model a slot runs is swapped (Swapper). Set once, as detection
// starts.
func (l *Library) SetSwap(s Swapper) { l.swap.Store(&s) }

func (l *Library) swapper() Swapper {
	if s := l.swap.Load(); s != nil {
		return *s
	}
	return nil
}

// keepOwn is AddOwn's work under muOwn: m is the checked model. swapping is whether a model a wake word
// slot is listening for may be replaced (the caller loads it again); undo, when it replaced something,
// puts back the model and manifest it replaced, and reports what kept it from doing so. write, when not
// nil, is asked before anything is written (AddOwnIf).
func (l *Library) keepOwn(m Model, model []byte, frames int, listening, fixed func(id string) bool, swapping bool, write func() bool) (Model, Outcome, func() error, error) {
	l.muOwn.Lock()
	defer l.muOwn.Unlock()

	var own int
	var replacing bool
	var replacingStock bool
	for _, have := range l.Ours() {
		if have.ID == m.ID {
			if !have.Uploaded && !have.FromImage {
				return Model{}, Unchanged, nil, fmt.Errorf("the device already has a wake word called %s that did not come from this page; change the phrase in the .json", m.ID)
			}
			replacing = true
			replacingStock = have.FromImage
		}
		if have.Uploaded && have.ID != m.ID {
			own++
		}
	}
	if replacing && fixed != nil && fixed(m.ID) {
		return Model{}, Unchanged, nil, ErrFixedWord
	}
	if replacing && !swapping && l.inUse(m.ID, listening) {
		return Model{}, Unchanged, nil, errors.New("the device is listening for the wake word this replaces; choose another first, then send it again")
	}
	if own >= MaxOwnModels {
		return Model{}, Unchanged, nil, fmt.Errorf("the device already keeps %d wake words sent from this page; remove one first", own)
	}

	man := manifest{
		Type:             "micro",
		WakeWord:         m.Phrase,
		Model:            m.ID + ".tflite",
		TrainedLanguages: m.Languages,
		Uploaded:         true,
	}
	man.Micro.SlidingWindowSize = m.Config.SlidingWindowSize
	man.Micro.FeatureStepSize = m.Config.FeaturesStepMs
	config, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return Model{}, Unchanged, nil, err
	}

	// The same files sent again (a script run twice, a retrain that changed nothing) write nothing:
	// each upload is a couple of megabytes of flash, and the slot already runs this model. That holds
	// for a stock word's place too, once its removal marker is there: the manifest written here is
	// never a stock word's own, so files that match are ones this page wrote before.
	needMarker := replacingStock || hasImageModel(m.ID)
	_, statErr := os.Stat(removedPath(l.dir, m.ID))
	hadMarker := statErr == nil
	if replacing && (!needMarker || hadMarker) {
		have, herr := os.ReadFile(modelPath(l.dir, m.ID))
		haveMan, merr := os.ReadFile(filepath.Join(l.dir, m.ID+".json"))
		if herr == nil && merr == nil && bytes.Equal(have, model) && bytes.Equal(haveMan, config) {
			got, _ := Find(l.Ours(), m.ID)
			slog.Info("wake word sent from the setup page is the one already kept", "id", m.ID)
			return got, Unchanged, nil, nil
		}
	}
	if write != nil && !write() {
		return Model{}, Unchanged, nil, ErrNotNow
	}

	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		return Model{}, Unchanged, nil, err
	}

	// The model is written under a name the directory listing does not take for a model, and tried in
	// the engine there, before anything is put in place.
	tmp, err := writeTemp(l.dir, model)
	if err != nil {
		return Model{}, Unchanged, nil, err
	}
	defer os.Remove(tmp) // gone already once it has been moved into place
	if err := runs(tmp, m.Config, frames); err != nil {
		return Model{}, Unchanged, nil, err
	}

	ctmp, err := writeTemp(l.dir, config)
	if err != nil {
		return Model{}, Unchanged, nil, err
	}
	defer os.Remove(ctmp)

	// The model goes first and the manifest after it, the reverse of a removal (remove): a manifest is
	// what says the page sent a model, and one put in place for a model that then failed to follow would
	// say it of whatever is under that id. The model being replaced is kept until the manifest is in, and
	// put back if it does not go in, so a failure leaves the one sent before as it was. Its manifest is
	// kept too, for undo: a slot that will not load the new model gets the old one back whole.
	path := modelPath(l.dir, m.ID)
	manPath := filepath.Join(l.dir, m.ID+".json")
	var old, oldMan []byte
	if replacing {
		if old, err = os.ReadFile(path); err != nil {
			return Model{}, Unchanged, nil, err
		}
		if oldMan, err = os.ReadFile(manPath); err != nil && !os.IsNotExist(err) {
			return Model{}, Unchanged, nil, err
		}
	}
	if needMarker && !hadMarker {
		if err := markRemoved(l.dir, m.ID); err != nil {
			return Model{}, Unchanged, nil, err
		}
	}
	if err := rename(tmp, path); err != nil {
		if needMarker && !hadMarker {
			os.Remove(removedPath(l.dir, m.ID))
		}
		return Model{}, Unchanged, nil, err
	}
	if err := rename(ctmp, manPath); err != nil {
		if restore := putBack(l.dir, path, old); restore != nil {
			slog.Error("putting back the wake word a failed upload replaced failed", "id", m.ID, "err", restore)
		}
		if needMarker && !hadMarker {
			os.Remove(removedPath(l.dir, m.ID))
		}
		return Model{}, Unchanged, nil, err
	}

	l.Reload()
	slog.Info("wake word sent from the setup page kept", "id", m.ID, "phrase", m.Phrase, "bytes", len(model), "replaced", replacing, "replaced_stock", replacingStock)
	got, _ := Find(l.Ours(), m.ID)

	var undo func() error
	if replacing {
		undo = func() error {
			l.muOwn.Lock()
			defer l.muOwn.Unlock()
			defer l.Reload()
			// The model goes back first: if it cannot, the new model and its manifest are still in place
			// together, and the caller says so. The removal marker a replaced stock word needed is taken
			// away only once both files are back, so boot.sh never copies a stock word over a model the
			// device could not put back.
			if err := putBack(l.dir, path, old); err != nil {
				slog.Error("putting back the wake word a replacement replaced failed", "id", m.ID, "file", "tflite", "err", err)
				return fmt.Errorf("the .tflite: %v", err)
			}
			if err := putBack(l.dir, manPath, oldMan); err != nil {
				slog.Error("putting back the wake word a replacement replaced failed", "id", m.ID, "file", "json", "err", err)
				return fmt.Errorf("the .json: %v", err)
			}
			if needMarker && !hadMarker {
				if err := os.Remove(removedPath(l.dir, m.ID)); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("the stock word's removal marker: %v", err)
				}
			}
			slog.Warn("wake word sent from the setup page put back to the one before", "id", m.ID)
			return nil
		}
	}
	did := Added
	if replacing {
		did = Replaced
	}
	return got, did, undo, nil
}

// ErrListening is what changing a model a slot is listening for fails with.
var ErrListening = errors.New("the device is listening for that wake word; choose another first")

// rename is os.Rename; a test has one that fails.
var rename = os.Rename

// putBack restores the model at path to what it was, old, or takes it away if there was none.
func putBack(dir, path string, old []byte) error {
	if old == nil {
		return os.Remove(path)
	}
	tmp, err := writeTemp(dir, old)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, path)
}

// RemoveOwn deletes a model the page sent. If it replaced a stock word the image carries, the removal
// marker is cleared and the stock word is copied back from ImageDir so the device returns to it. A
// model a slot is listening for is refused, by listening (the saved selection) or by a selection under
// way (Ensure): the engine has it loaded, and the device would go on listening for a word it no longer
// lists. The check is made under muOwn, which a selection takes too, so one cannot slip in between the
// check and the delete.
func (l *Library) RemoveOwn(id string, listening func(id string) bool) error {
	if !safename.OK(id) {
		return errors.New("that is not one of the wake words sent from this page")
	}
	l.muOwn.Lock()
	defer l.muOwn.Unlock()

	m, ok := Find(l.Ours(), id)
	if !ok || !m.Uploaded {
		return errors.New("that is not one of the wake words sent from this page")
	}
	if l.inUse(id, listening) {
		return ErrListening
	}
	if err := remove(l.dir, m); err != nil {
		return err
	}
	if err := os.Remove(removedPath(l.dir, id)); err != nil && !os.IsNotExist(err) {
		l.Reload()
		return err
	}
	restored := false
	if hasImageModel(id) {
		if err := copyStock(ImageDir, l.dir, id); err != nil {
			l.Reload()
			return err
		}
		restored = true
	}
	l.Reload()
	if restored {
		slog.Info("wake word sent from the setup page removed; stock word put back", "id", m.ID, "phrase", m.Phrase)
	} else {
		slog.Info("wake word sent from the setup page removed", "id", m.ID, "phrase", m.Phrase)
	}
	return nil
}

// RemoveStock deletes a stock wake word the image carried and writes a <id>.removed marker beside the
// models so boot.sh's copy-back skips it across reboots. Held to the same in-use guard as RemoveOwn.
func (l *Library) RemoveStock(id string, listening func(id string) bool) error {
	if !safename.OK(id) {
		return errors.New("that is not one of the device's stock wake words")
	}
	l.muOwn.Lock()
	defer l.muOwn.Unlock()

	m, ok := Find(l.Ours(), id)
	if !ok || !m.FromImage || !StockRestorable(id) {
		return errors.New("that is not one of the device's stock wake words")
	}
	if l.inUse(id, listening) {
		return ErrListening
	}
	_, statErr := os.Stat(removedPath(l.dir, id))
	hadMarker := statErr == nil
	if !hadMarker {
		if err := markRemoved(l.dir, id); err != nil {
			return err
		}
	}
	if err := remove(l.dir, m); err != nil {
		if !hadMarker {
			os.Remove(removedPath(l.dir, id))
		}
		return err
	}
	l.Reload()
	slog.Info("stock wake word removed", "id", m.ID, "phrase", m.Phrase)
	return nil
}

// RestoreStock clears every <id>.removed marker in the model directory and copies any missing stock
// wake words back from ImageDir now. Words already present in the directory (such as a stock word
// replaced by an upload) are left alone. Returns how many stock words were copied back.
func (l *Library) RestoreStock() (int, error) {
	l.muOwn.Lock()
	defer l.muOwn.Unlock()

	var firstErr error
	var cleared bool
	entries, err := os.ReadDir(l.dir)
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), removedSuffix) {
			continue
		}
		if err := os.Remove(filepath.Join(l.dir, e.Name())); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		cleared = true
	}

	copied := 0
	if src := ImageDir; src != "" {
		stock, err := os.ReadDir(src)
		if err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = err
			}
		} else if len(stock) > 0 {
			if err := os.MkdirAll(l.dir, 0o755); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				for _, e := range stock {
					if e.IsDir() || filepath.Ext(e.Name()) != ".tflite" {
						continue
					}
					id := strings.TrimSuffix(e.Name(), ".tflite")
					if !safename.OK(id) {
						continue
					}
					if _, err := os.Stat(modelPath(l.dir, id)); err == nil {
						continue
					}
					if err := copyStock(src, l.dir, id); err != nil {
						slog.Error("putting back a stock wake word failed", "id", id, "err", err)
						if firstErr == nil {
							firstErr = err
						}
						continue
					}
					copied++
				}
			}
		}
	}

	if copied > 0 {
		l.Reload()
		slog.Info("stock wake words put back from the image", "models", copied)
	} else if cleared {
		slog.Info("removed stock wake word markers cleared")
	}
	return copied, firstErr
}

// HasMissingStock reports whether any stock wake word was removed (a <id>.removed marker with no
// model installed under that id) or is present in ImageDir and missing from the device's model
// directory.
func (l *Library) HasMissingStock() bool {
	installed := map[string]bool{}
	entries, err := os.ReadDir(l.dir)
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	var markers []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		switch {
		case strings.HasSuffix(name, ".tflite"):
			installed[strings.TrimSuffix(name, ".tflite")] = true
		case strings.HasSuffix(name, removedSuffix):
			markers = append(markers, strings.TrimSuffix(name, removedSuffix))
		}
	}
	for _, id := range markers {
		if !installed[id] && StockRestorable(id) {
			return true
		}
	}
	if src := ImageDir; src != "" {
		stock, err := os.ReadDir(src)
		if err == nil {
			for _, e := range stock {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".tflite") {
					id := strings.TrimSuffix(e.Name(), ".tflite")
					if safename.OK(id) && !installed[id] {
						return true
					}
				}
			}
		}
	}
	return false
}

// removedSuffix marks a stock wake word the owner removed or replaced on the setup page, so boot.sh
// does not copy it back from ImageDir on the next start.
const removedSuffix = ".removed"

func removedPath(dir, id string) string { return filepath.Join(dir, id+removedSuffix) }

func markRemoved(dir, id string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := writeTemp(dir, nil)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, removedPath(dir, id)); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// StockRestorable is whether a stock word removed from the setup page can be put back here: the image
// still carries it (ImageDir), or the Panel app copies it back. A Fire OS daemon has neither, so it is
// offered no Remove for stock words.
func StockRestorable(id string) bool { return appRestoresStock || hasImageModel(id) }

func hasImageModel(id string) bool {
	if ImageDir == "" || !safename.OK(id) {
		return false
	}
	_, err := os.Stat(modelPath(ImageDir, id))
	return err == nil
}

// copyStock copies a stock wake word's .tflite and optional .json from srcDir into dstDir through
// temporary files, model first and manifest second.
func copyStock(srcDir, dstDir, id string) error {
	model, err := os.ReadFile(modelPath(srcDir, id))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	mtmp, err := writeTemp(dstDir, model)
	if err != nil {
		return err
	}
	defer os.Remove(mtmp)

	var ctmp string
	man, err := os.ReadFile(filepath.Join(srcDir, id+".json"))
	switch {
	case err == nil:
		ctmp, err = writeTemp(dstDir, man)
		if err != nil {
			return err
		}
		defer os.Remove(ctmp)
	case !os.IsNotExist(err):
		return err
	}

	dstModel := modelPath(dstDir, id)
	if err := os.Rename(mtmp, dstModel); err != nil {
		return err
	}
	if ctmp != "" {
		if err := os.Rename(ctmp, filepath.Join(dstDir, id+".json")); err != nil {
			os.Remove(dstModel)
			return err
		}
	}
	return nil
}

// inUse is whether a slot is listening for the model, or a selection under way asks for it. Held with
// muOwn.
func (l *Library) inUse(id string, listening func(id string) bool) bool {
	return slices.Contains(l.selecting, id) || listening != nil && listening(id)
}

// uploadPrefix starts the name of a model or manifest being written (writeTemp).
const uploadPrefix = ".upload-"

// sweepUploads deletes what uploads left in dir under their temporary names: a power cut in the middle
// of one leaves up to a model's worth behind, and nothing else would ever take it away. Called as the
// library is made, before anything can be sending one.
func sweepUploads(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), uploadPrefix) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
				slog.Info("an unfinished wake word upload was deleted", "file", e.Name())
			}
		}
	}
}

// writeTemp writes b to a new file in dir under a name that does not end in .tflite or .json, so
// nothing lists it while it is written, and hands back its path.
func writeTemp(dir string, b []byte) (string, error) {
	f, err := os.CreateTemp(dir, uploadPrefix+"*")
	if err != nil {
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
