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

// Holds is whether the recording has every one of words (those the recorded stage took).
func (r *Recording) Holds(words []string) bool {
	for _, w := range words {
		if !slices.Contains(r.Staged.Words, w) {
			return false
		}
	}
	return true
}

// ReplayOrStage replays r to sink, or, when what it holds for words is over lim, runs stage instead: the
// recording is made at a far larger limit and keeps every regional variant of Alexa, where a stage at lim
// leaves out the least preferred ones that do not fit (#866). Replay checks the limits before it writes
// anything, so stage starts on a sink with nothing of the recording in it.
func ReplayOrStage(r *Recording, sink StageSink, words []string, lim StageLimits, stage func() (Staged, error)) (Staged, error) {
	staged, err := r.Replay(sink, words, lim)
	if errors.Is(err, ErrLimit) && stage != nil {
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
	keep := func(rel string) bool {
		w := recordedWord(rel)
		return w == "" || slices.Contains(out.Words, w)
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
		return Staged{}, fmt.Errorf("%w: staged bytes %d exceed %d", ErrLimit, out.Bytes, lim.MaxBytes)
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
