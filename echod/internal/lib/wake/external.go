package wake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safename"
)

// Models Home Assistant offers from its own custom_wake_words directory, which is how a wake word is
// added without touching the device: two files are dropped in that directory, and Home Assistant
// hands them to every satellite that asks for its configuration.
//
// What it offers is the config, with the model beside it, and the hash and size are the model's. So
// this fetches the config to learn the model's name, fetches the model, and refuses it unless both
// match — a wake word that runs on a truncated download would fail in a way nobody could read.

const fetchTimeout = 30 * time.Second

// The id is Home Assistant's, not ours: it arrives in the offer and comes back in the selection,
// and both are messages from whatever is on the other end of the connection. It names two files in
// the model directory, which the daemon reads as root, so an id that is not a plain file name is
// refused here — at the two doors everything else goes through — rather than repaired.

// Have reports whether the offered model is already on disk and is the one being offered.
func Have(dir string, o esphome.ExternalWakeWord) bool {
	if !safename.OK(o.ID) || strings.HasPrefix(o.ID, AddonPrefix) {
		return false
	}

	data, err := os.ReadFile(modelPath(dir, o.ID))
	if err != nil {
		return false
	}
	return matches(data, o) == nil
}

// Adopt downloads a model unless it is already there, and returns it ready to load.
func Adopt(ctx context.Context, dir string, o esphome.ExternalWakeWord) (Model, error) {
	if strings.HasPrefix(o.ID, AddonPrefix) {
		return Model{}, fmt.Errorf("wake: %q uses the %q prefix reserved for add-ons", o.ID, AddonPrefix)
	}
	if !safename.OK(o.ID) {
		return Model{}, fmt.Errorf("wake: %q is not a name a model can be kept under", o.ID)
	}
	if Have(dir, o) {
		// One the image carries (or a retired one this device still uses) stays the image's, even when
		// Home Assistant hosts the same file: it stays on the approximate front end (image.go).
		if activeFromImage(o.ID, o.Hash) {
			return load(dir, o.ID), nil
		}
		if err := markFromHomeAssistant(dir, o); err != nil {
			return Model{}, err
		}
		return load(dir, o.ID), nil
	}

	config, err := get(ctx, o.URL)
	if err != nil {
		return Model{}, fmt.Errorf("wake: config for %s: %w", o.ID, err)
	}

	var m manifest
	if err := json.Unmarshal(config, &m); err != nil {
		return Model{}, fmt.Errorf("wake: config for %s: %w", o.ID, err)
	}
	if m.Model == "" {
		return Model{}, fmt.Errorf("wake: config for %s names no model", o.ID)
	}

	model, err := get(ctx, beside(o.URL, m.Model))
	if err != nil {
		return Model{}, fmt.Errorf("wake: model for %s: %w", o.ID, err)
	}
	if err := matches(model, o); err != nil {
		return Model{}, fmt.Errorf("wake: model for %s: %w", o.ID, err)
	}

	// The offer knows what to call it and what it was trained on; the config knows how to run it.
	m.WakeWord = o.Phrase
	m.TrainedLanguages = o.TrainedLanguages
	m.Model = filepath.Base(modelPath(dir, o.ID))
	m.Uploaded = false // Home Assistant's config does not get to say it came from the setup page
	m.FromHomeAssistant = true

	if err := write(dir, o.ID, model, m); err != nil {
		return Model{}, err
	}
	return load(dir, o.ID), nil
}

// matches checks a download against what was offered.
func matches(model []byte, o esphome.ExternalWakeWord) error {
	if uint32(len(model)) != o.Size {
		return fmt.Errorf("%d bytes, offered as %d", len(model), o.Size)
	}

	sum := sha256.Sum256(model)
	if got := hex.EncodeToString(sum[:]); got != o.Hash {
		return fmt.Errorf("hash %s, offered as %s", got, o.Hash)
	}
	return nil
}

// write puts the model and its manifest in place, through temporary files: a half-written model that
// looked installed would be adopted on the next start and fail there instead of here.
func write(dir, id string, model []byte, m manifest) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	config, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}

	for _, f := range []struct {
		path string
		data []byte
	}{
		{modelPath(dir, id), model},
		{filepath.Join(dir, id+".json"), config},
	} {
		tmp := f.path + ".tmp"
		if err := os.WriteFile(tmp, f.data, 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, f.path); err != nil {
			return err
		}
	}
	return nil
}

func get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	client := &http.Client{Timeout: fetchTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

// beside is a sibling of url, which is where Home Assistant serves the model: the whole directory is
// static, so the config's own path with the last segment replaced is the model's.
func beside(url, name string) string {
	cut := len(url) - len(path.Base(url))
	return url[:cut] + name
}

// markFromHomeAssistant records in a model's manifest that Home Assistant offered it, for one adopted
// before Adopt wrote that down: it is the same model, and should run the way one adopted today does.
// A model with no manifest gets one made from the offer, as Adopt would have written it. With only the
// mark in it, the phrase would come from the id rather than from what Home Assistant calls the word.
func markFromHomeAssistant(dir string, o esphome.ExternalWakeWord) error {
	id := o.ID
	path := filepath.Join(dir, id+".json")
	var m manifest
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &m); err != nil {
			return fmt.Errorf("wake: manifest for %s: %w", id, err)
		}
	case os.IsNotExist(err):
		m.WakeWord = o.Phrase
		m.TrainedLanguages = o.TrainedLanguages
		m.Model = filepath.Base(modelPath(dir, id))
	default:
		return err
	}
	if m.FromHomeAssistant {
		return nil
	}
	m.FromHomeAssistant = true
	config, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, config, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func modelPath(dir, id string) string { return filepath.Join(dir, id+".tflite") }
