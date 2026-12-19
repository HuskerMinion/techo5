package extract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// Recording keeps what a stage wrote, in order, so a smaller choice of words can be written again
// without reading the source a second time: the setup page's reader stages every word a file holds
// while it lists them, and sends only the words the owner then ticks.
type Recording struct {
	entries []recorded
	Staged  Staged // what the recorded stage reported
}

type recorded struct {
	rel  string
	dir  bool
	mode fs.FileMode
	data []byte
}

// Mkdir records a directory (StageSink).
func (r *Recording) Mkdir(rel string, mode fs.FileMode) error {
	r.entries = append(r.entries, recorded{rel: rel, dir: true, mode: mode})
	return nil
}

// WriteFile records a file's contents (StageSink).
func (r *Recording) WriteFile(rel string, mode fs.FileMode, size int64, src io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(src, size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return fmt.Errorf("%w: %s is %d bytes, not %d", ErrFormat, rel, len(data), size)
	}
	r.entries = append(r.entries, recorded{rel: rel, mode: mode, data: data})
	return nil
}

// recordedWord is the word folder a recorded path is in, or "" outside one (Alexa's included).
func recordedWord(rel string) string {
	rest, ok := strings.CutPrefix(rel, "local/models/keyword/")
	if !ok {
		return ""
	}
	_, afterLoc, ok := strings.Cut(rest, "/")
	if !ok {
		return ""
	}
	word, _, _ := strings.Cut(afterLoc, "/")
	if word == keywords.Alexa || !keywords.ValidWord(word) {
		return ""
	}
	return word
}

// recordedAlexa is the locale of the Alexa folder a recorded path is in (the folder itself included).
func recordedAlexa(rel string) (string, bool) {
	rest, ok := strings.CutPrefix(rel, "local/models/keyword/")
	if !ok {
		return "", false
	}
	loc, afterLoc, ok := strings.Cut(rest, "/")
	if !ok {
		return "", false
	}
	word, _, _ := strings.Cut(afterLoc, "/")
	return loc, word == keywords.Alexa
}

// variants are the regional variants of Alexa the recording holds, the most preferred first, as a stage
// splits them off (splitStageVariants): every Alexa folder but en-US's and the first other one, which
// the stage writes before them. bytes is what each one's files take.
func (r *Recording) variants() (locs []string, bytes map[string]int64) {
	bytes = map[string]int64{}
	var alexa []string
	for _, e := range r.entries {
		loc, ok := recordedAlexa(e.rel)
		if !ok || loc == stageRequiredLocale || e.dir {
			continue
		}
		if !slices.Contains(alexa, loc) {
			alexa = append(alexa, loc)
		}
		bytes[loc] += int64(len(e.data))
	}
	if len(alexa) < 2 {
		return nil, bytes
	}
	return alexa[1:], bytes
}

// Holds is whether the recording has every one of words (those the recorded stage took).
func (r *Recording) Holds(words []string) bool {
	for _, w := range words {
		if !slices.Contains(r.Staged.Words, w) {
			return false
		}
	}
	return true
}

// errReplayOver is a replay whose files that must go (the engine, Alexa in en-US and in the first
// language, the words) are over the byte limit with every regional variant left out: a stage at that
// limit takes the same files and is refused the same way.
var errReplayOver = errors.New("what must go does not fit")

// ReplayOrStage replays r to sink, or, when what it holds for words is over one of lim's other limits,
// runs stage instead. Over the byte limit, Replay leaves out the regional variants of Alexa that do not
// fit as a stage at lim does (#866), and what must go over it is refused as a stage would refuse it,
// without the source read again for that (#1066). Replay checks the limits before it writes anything,
// so stage starts on a sink with nothing of the recording in it.
func ReplayOrStage(r *Recording, sink StageSink, words []string, lim StageLimits, stage func() (Staged, error)) (Staged, error) {
	staged, err := r.Replay(sink, words, lim)
	if errors.Is(err, ErrLimit) && !errors.Is(err, errReplayOver) && stage != nil {
		return stage()
	}
	return staged, err
}

// Replay writes the recording again to sink with only words' folders besides the rest it holds
// (engine, Alexa), and returns what a stage of just those words would report, within lim.
func (r *Recording) Replay(sink StageSink, words []string, lim StageLimits) (Staged, error) {
	lim, err := normalizeStageLimits(lim)
	if err != nil {
		return Staged{}, err
	}
	out := Staged{Locales: slices.Clone(r.Staged.Locales), FoundWords: slices.Clone(r.Staged.FoundWords)}
	for _, w := range r.Staged.Words {
		if slices.Contains(words, w) {
			out.Words = append(out.Words, w)
		}
	}
	// The regional variants of Alexa the recording holds, the most preferred first, and what each takes:
	// over the limit they are left out from the least preferred on, as a stage at lim leaves them out
	// (#866), rather than the source being read again (#1066).
	variants, variantBytes := r.variants()
	var dropped []string
	keep := func(rel string) bool {
		if loc, ok := recordedAlexa(rel); ok && slices.Contains(dropped, loc) {
			return false
		}
		w := recordedWord(rel)
		return w == "" || slices.Contains(out.Words, w)
	}
	var core int64
	for _, e := range r.entries {
		if loc, ok := recordedAlexa(e.rel); ok && slices.Contains(variants, loc) {
			continue
		}
		if !e.dir && keep(e.rel) {
			core += int64(len(e.data))
		}
	}
	left := lim.MaxBytes - core
	for i, loc := range variants {
		if variantBytes[loc] > left {
			dropped = append(dropped, variants[i:]...)
			break
		}
		left -= variantBytes[loc]
	}
	if len(dropped) > 0 {
		out.Locales = slices.DeleteFunc(out.Locales, func(l string) bool { return slices.Contains(dropped, l) })
		out.Dropped = append(slices.Clone(r.Staged.Dropped), dropped...)
		slices.Sort(out.Dropped)
	} else {
		out.Dropped = slices.Clone(r.Staged.Dropped)
	}
	for _, e := range r.entries {
		if e.dir || !keep(e.rel) {
			continue
		}
		// Counted as the stage counts them (and the device, receiving them, again).
		out.Files++
		out.Bytes += int64(len(e.data))
		switch {
		case strings.HasPrefix(e.rel, "lib/"):
			out.Libs++
		case strings.HasPrefix(e.rel, "local/models/keyword/"):
			out.ModelFiles++
		}
	}
	switch {
	case out.Bytes > lim.MaxBytes:
		return Staged{}, fmt.Errorf("%w: staged bytes %d exceed %d: %w", ErrLimit, out.Bytes, lim.MaxBytes, errReplayOver)
	case out.ModelFiles > lim.MaxModelFiles:
		return Staged{}, fmt.Errorf("%w: model files %d exceed %d", ErrLimit, out.ModelFiles, lim.MaxModelFiles)
	case out.Libs > lim.MaxLibs:
		return Staged{}, fmt.Errorf("%w: libraries %d exceed %d", ErrLimit, out.Libs, lim.MaxLibs)
	}
	// Written as a stage of those words writes them: each word's folder in the order asked (a stage
	// takes the words in that order), and a folder above them only when something is written in it.
	var kept []recorded
	for _, e := range r.entries {
		if keep(e.rel) {
			kept = append(kept, e)
		}
	}
	used := func(dir string) bool {
		for _, e := range kept {
			if strings.HasPrefix(e.rel, dir+"/") && !e.dir {
				return true
			}
		}
		return false
	}
	kept = slices.DeleteFunc(kept, func(e recorded) bool { return e.dir && recordedWord(e.rel) == "" && !used(e.rel) })
	// A language's folder that holds only words goes with the first of them.
	rank := func(rel string) int {
		if w := recordedWord(rel); w != "" {
			return 1 + slices.Index(words, w)
		}
		rest, ok := strings.CutPrefix(rel, "local/models/keyword/")
		if !ok || strings.Contains(rest, "/") {
			return 0
		}
		best := 0
		for _, e := range kept {
			if !strings.HasPrefix(e.rel, rel+"/") {
				continue
			}
			w := recordedWord(e.rel)
			if w == "" {
				return 0
			}
			if r := 1 + slices.Index(words, w); best == 0 || r < best {
				best = r
			}
		}
		return best
	}
	// The words' entries go back in the places words took, folders first as a stage writes them.
	var slots []int
	var wordEntries []recorded
	for i, e := range kept {
		if rank(e.rel) > 0 {
			slots = append(slots, i)
			wordEntries = append(wordEntries, e)
		}
	}
	slices.SortStableFunc(wordEntries, func(a, b recorded) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		return rank(a.rel) - rank(b.rel)
	})
	for i, at := range slots {
		kept[at] = wordEntries[i]
	}
	for _, e := range kept {
		if e.dir {
			err = sink.Mkdir(e.rel, e.mode)
		} else {
			err = sink.WriteFile(e.rel, e.mode, int64(len(e.data)), bytes.NewReader(e.data))
		}
		if err != nil {
			return Staged{}, err
		}
	}
	return out, nil
}
