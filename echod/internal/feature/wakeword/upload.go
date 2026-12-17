package wakeword

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// A wake word of the owner's own, sent as two files: from the setup page's script, or from a script of
// theirs through the signed remote API, which somebody retraining a word on several devices uses to
// send it to all of them at once. Both read the files and keep them here, so neither has checks of its
// own that the other lacks.

// MaxUpload is the most a request carrying a wake word may be: both files and room for the form around
// them. The caller stops the body there (http.MaxBytesReader).
const MaxUpload = wake.MaxOwnManifest + wake.MaxOwnModel + 64<<10

// UploadProblem is what is wrong with a wake word sent, as a status and a word of the catalog
// (lib/locale) with its arguments: the setup page says it in the screen's language, the remote API in
// English.
type UploadProblem struct {
	Status int
	Key    string
	Args   []any
}

// Text is the problem in lang ("" is English).
func (p *UploadProblem) Text(lang string) string {
	t := locale.Text(lang, p.Key)
	if len(p.Args) > 0 {
		t = fmt.Sprintf(t, p.Args...)
	}
	return t
}

func (p *UploadProblem) Error() string { return p.Text("") }

// tooLarge is whether err is a request body stopped at the most it may be (http.MaxBytesReader).
func tooLarge(err error) bool {
	var big *http.MaxBytesError
	return errors.As(err, &big)
}

// ReadUpload reads the .json and then the .tflite from the parts of a form still to come, each no
// further than the most it may be. The names the files are given are not read. Past the most the
// request may be, the body stops with an error of its own, which is the files being too big rather
// than anything going wrong on the way. A problem is an *UploadProblem.
func ReadUpload(mr *multipart.Reader) (manifest, model []byte, err error) {
	tooBig := &UploadProblem{http.StatusRequestEntityTooLarge, "web_wakewords_too_big_d_d", []any{wake.MaxOwnModel >> 10, wake.MaxOwnManifest >> 10}}
	p, err := mr.NextPart()
	if tooLarge(err) {
		return nil, nil, tooBig
	}
	if err != nil || p.FormName() != "manifest" {
		return nil, nil, &UploadProblem{Status: http.StatusBadRequest, Key: "web_wakewords_no_json"}
	}
	manifest, err = io.ReadAll(io.LimitReader(p, wake.MaxOwnManifest+1))
	if tooLarge(err) {
		return nil, nil, tooBig
	}
	if err != nil {
		return nil, nil, &UploadProblem{Status: http.StatusBadRequest, Key: "web_wakewords_json_not_whole"}
	}
	p, err = mr.NextPart()
	if tooLarge(err) {
		return nil, nil, tooBig
	}
	if err != nil || p.FormName() != "model" {
		return nil, nil, &UploadProblem{Status: http.StatusBadRequest, Key: "web_wakewords_no_tflite"}
	}
	model, err = io.ReadAll(io.LimitReader(p, wake.MaxOwnModel+1))
	if tooLarge(err) {
		return nil, nil, tooBig
	}
	if err != nil {
		return nil, nil, &UploadProblem{Status: http.StatusBadRequest, Key: "web_wakewords_tflite_not_whole"}
	}
	return manifest, model, nil
}

// Kept is a wake word sent and kept: the model as the device now has it, whether it replaced one under
// the same id, and whether one of Home Assistant's wake word slots is set to it.
type Kept struct {
	Model     wake.Model
	Replaced  bool
	Listening bool
}

// Keep keeps a wake word read by ReadUpload in lib (wake.Library.AddOwn), replacing one a wake word slot
// is listening for in place, and has Home Assistant ask again what the device can hear once it is idle.
// The same files sent again change nothing (wake.Unchanged, as this call saw it), and then Home
// Assistant's connection is not dropped for nothing: a script run again on every device would
// otherwise cut each one off. What is wrong with the files is the library's to say, in English.
func Keep(lib *wake.Library, manifest, model []byte) (Kept, error) {
	return KeepIf(lib, manifest, model, nil)
}

// KeepIf is Keep, but asks write before anything is written, once the files are known to differ from
// what is kept, and writes nothing when it answers false (wake.Library.AddOwnIf, wake.ErrNotNow). The
// remote API limits how often a script may change a wake word with it.
func KeepIf(lib *wake.Library, manifest, model []byte, write func() bool) (Kept, error) {
	m, did, err := lib.AddOwnIf(manifest, model, Listening, FixedWord, write)
	if err != nil {
		return Kept{}, err
	}
	replaced := did == wake.Replaced
	if did != wake.Unchanged {
		ReconnectWhenIdle()
	}
	return Kept{Model: m, Replaced: replaced, Listening: assistantWord(m.ID)}, nil
}

// assistantWord is whether one of Home Assistant's wake word slots is set to the id, as the selection
// was last saved.
func assistantWord(id string) bool {
	for _, s := range config.Get().Wake.Slots(Slots) {
		if s.ID == id {
			return true
		}
	}
	return false
}

// FixedWord is whether the stop word, the hang-up word or a command word is the id. Each loads in a slot
// of its own that keeps the model it has, so one of them would go on running whatever replaced it on
// disk.
func FixedWord(id string) bool {
	if id == "" {
		return false
	}
	w := config.Get().Wake
	return w.Stop.ModelID() == id || w.Hangup.ModelID() == id || slices.ContainsFunc(w.CommandWords(), func(c config.CommandWord) bool {
		return c.ID == id
	})
}

// Listening is whether a slot is listening for the model, as the selection was last saved, or it is the
// stop word, the hang-up word or a command word: a model any of them has loaded would go on running
// whatever replaced it on disk, so it is not removed.
func Listening(id string) bool {
	return assistantWord(id) || FixedWord(id)
}
