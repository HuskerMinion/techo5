package vendorwake

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// Fire OS downloads newer wake word models, and those for a language its system partition lacks: a UK Echo
// Dot 4 has its en-GB Alexa there alone. They are on Fire OS's data partition, which is TECHO5's /data too:
//
//	/data/davs/requests/<name>                     what was asked for, as JSON: the word (artifactKey), the
//	                                               language (filters.locale) and the folder it came in (resourceId)
//	/data/davs/resources/<resourceId>/unpacked/    the model set, as in a keyword folder of the system
//
// The folder itself doesn't say its language, so one no request names is not taken. All of it is only ever
// read: it can be the only copy.

// DavsDir is where Fire OS keeps what it downloaded.
const DavsDir = "/data/davs"

const (
	maxDavsRequests     = 2048
	maxDavsRequestBytes = 64 << 10
)

// errNoAlexa is a source with no Alexa model set in any language.
var errNoAlexa = errors.New("no " + keywordWord + " model directory found in any language")

// davsRequest is the part read of a file in requests.
type davsRequest struct {
	Type    string `json:"artifactType"`
	Key     string `json:"artifactKey"`
	Filters struct {
		Locale []string `json:"locale"`
	} `json:"filters"`
	Resource string `json:"resourceId"`
	Expiry   int64  `json:"requestExpiry"` // the later of two for one language is the newer
}

// downloadedAlexa is the folders of the Alexa model sets Fire OS downloaded, by language, and whether there
// are any whose language no request says.
func downloadedAlexa(davs string) (sets map[string]string, unlabeled bool) {
	sets = map[string]string{}
	entries, err := os.ReadDir(filepath.Join(davs, "requests"))
	if err != nil {
		slog.Info("vendor wake: Fire OS's downloads can't be read", "err", err)
	}
	expiry := map[string]int64{}
	named := map[string]bool{}
	for _, e := range entries[:min(len(entries), maxDavsRequests)] {
		if !e.Type().IsRegular() {
			continue
		}
		raw, err := readRegularNoFollow(filepath.Join(davs, "requests", e.Name()), maxDavsRequestBytes)
		var r davsRequest
		if err != nil || json.Unmarshal(raw, &r) != nil || r.Type != "wakeword" || !strings.EqualFold(r.Key, keywordWord) ||
			!isSafeBaseName(r.Resource) {
			continue
		}
		dir, ok := davsModelDir(davs, r.Resource)
		if !ok {
			continue
		}
		for _, loc := range r.Filters.Locale[:min(len(r.Filters.Locale), keywords.MaxLocales)] {
			if !isValidWantLocale(loc) || !keywords.ValidLocale(loc) {
				continue
			}
			named[r.Resource] = true
			if sets[loc] == "" || r.Expiry > expiry[loc] {
				sets[loc], expiry[loc] = dir, r.Expiry
			}
		}
	}
	folders, _ := os.ReadDir(filepath.Join(davs, "resources"))
	for _, f := range folders {
		if strings.HasPrefix(f.Name(), "wakeword_alexa_") && !named[f.Name()] {
			if _, ok := davsModelDir(davs, f.Name()); ok {
				unlabeled = true
			}
		}
	}
	return sets, unlabeled
}

// davsModelDir is the resolved folder of a downloaded model set: one with a pryon.manifest, itself inside
// the download's folder.
func davsModelDir(davs, resource string) (string, bool) {
	root, err := filepath.EvalSymlinks(filepath.Join(davs, "resources"))
	if err != nil {
		return "", false
	}
	top := filepath.Join(root, resource)
	if st, err := os.Lstat(top); err != nil || !st.IsDir() {
		return "", false
	}
	for _, dir := range []string{filepath.Join(top, "unpacked"), top} {
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			continue
		}
		if st, err := os.Lstat(filepath.Join(dir, "pryon.manifest")); err == nil && st.Mode().IsRegular() {
			return dir, true
		}
	}
	return "", false
}

// planDownloaded is planModels' Alexa from what Fire OS downloaded, in the languages keywords.Pick chooses.
// It returns the files, the languages taken, and all there are, sorted.
func planDownloaded(davs string, locales []string) (planned []plannedFile, taken, held []string, err error) {
	sets, unlabeled := downloadedAlexa(davs)
	held = slices.Sorted(maps.Keys(sets))
	if len(held) == 0 {
		if unlabeled {
			return nil, nil, nil, fmt.Errorf("%w; Fire OS downloaded one, but nothing on this unit says in which language", errNoAlexa)
		}
		return nil, nil, nil, errNoAlexa
	}
	fileCount := 0
	for _, d := range keywords.Pick(nil, locales, held, func(loc, word string) bool { return word == keywordWord && sets[loc] != "" }) {
		dir := sets[d.Locale]
		files, err := walkModelDir(dir, dir, path.Join("system", d.Path()), map[string]bool{dir: true}, 0, &fileCount)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("downloaded locale %s: %w", d.Locale, err)
		}
		planned = append(planned, files...)
		taken = append(taken, d.Locale)
	}
	slog.Info("vendor wake: the Fire OS system has no Alexa; taking the one it downloaded", "locales", taken, "held", held)
	return planned, taken, held, nil
}
