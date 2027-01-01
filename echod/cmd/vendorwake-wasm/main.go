//go:build js && wasm

// Command vendorwake-wasm reads the owner's Fire OS file on the owner's own computer, in a Web
// Worker of the setup page, so a device that already holds Amazon's engine is sent only the wake
// word folders it is to add instead of reading a large update file itself (owner, 2026-12-18).
//
// It runs the same extractor the device runs in its sandbox and writes the same stream the device's
// extractor writes; the device checks that stream as it checks its own extractor's, and takes words
// alone from it. Nothing is sent anywhere but back to the page.
//
// The worker posts it {op, file, board, locales, words, full}:
//
//	op "list":   reads the file and posts {op: "list", device, build, found, own, engine}; while it reads, it
//	             also stages every Amazon wake word the file holds (and, with full and a file for this
//	             model, Amazon's engine and Alexa) in memory
//	op "stream": posts {op: "stream", data, words}, the words asked for (with full set, a file for
//	             this device's own model gives Amazon's engine and Alexa as well): from what the list
//	             staged when it holds them, so the file is read once, else read again
//
// and gets {op: "progress", read} while it reads, or {op: "error", kind, msg} (kind: wrong_board,
// incremental, limit, no_engine, encrypted or unreadable).
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"syscall/js"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
)

func main() {
	js.Global().Set("techo5WakeWords", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 1 {
			return nil
		}
		req := args[0]
		// The work runs off the callback, which must return before anything blocks.
		go handle(req)
		return nil
	}))
	select {}
}

func post(msg map[string]any) {
	js.Global().Call("postMessage", js.ValueOf(msg))
}

func postError(err error) {
	kind := "unreadable"
	switch {
	case errors.Is(err, extract.ErrWrongBoard):
		kind = "wrong_board"
	case errors.Is(err, extract.ErrIncremental):
		kind = "incremental"
	case errors.Is(err, extract.ErrLimit):
		// Over the size a copy keeps: on a copy, the words ticked are more than fit beside Amazon's
		// engine (#1066), which the page says, not that the file could not be read.
		kind = "limit"
	case errors.Is(err, errNoEngine):
		kind = "no_engine"
	case errors.Is(err, extract.ErrUnsupported) && strings.Contains(strings.ToLower(err.Error()), "encrypted"):
		// As the device says it of a file it reads (upload.ClassifyError).
		kind = "encrypted"
	}
	post(map[string]any{"op": "error", "kind": kind, "msg": err.Error()})
}

// errNoEngine is a file for this model asked for Amazon's engine that holds none.
var errNoEngine = fmt.Errorf("%w: this file holds no Amazon wake engine", extract.ErrNotFound)

func jsStrings(v js.Value) []string {
	if v.IsUndefined() || v.IsNull() {
		return nil
	}
	out := make([]string, v.Length())
	for i := range out {
		out[i] = v.Index(i).String()
	}
	return out
}

// amazonWords are the Amazon wake words besides Alexa the list stages ahead (owner, 2026-12-18): a
// word outside them is still listed, and read again when ticked.
var amazonWords = []string{"AMAZON", "COMPUTER", "ECHO", "HEY_DISNEY"}

// listed is what the last list staged, for the file, board, locales and kind it was read for. id is the
// number the list reply carried: the page sends it back with the words ticked. A File posted to a worker
// arrives as a new object each time, so the file itself cannot say it is the one listed.
var listed struct {
	id      int
	file    js.Value
	board   string
	locales string
	full    bool
	info    extract.SourceInfo
	rec     *extract.Recording
}

// recordLimits are the in-memory stage's: every word at once may be more than one copy takes, so the
// copy's own limits are checked when the words ticked are written out (Recording.Replay).
func recordLimits() extract.StageLimits {
	lim := extract.DefaultStageLimits()
	lim.MaxBytes = 400 << 20
	lim.MaxModelFiles = 4000
	return lim
}

// lists numbers the lists read, so a list's number is never reused.
var lists int

func handle(req js.Value) {
	defer func() {
		if r := recover(); r != nil {
			post(map[string]any{"op": "error", "kind": "unreadable", "msg": fmt.Sprint(r)})
		}
	}()
	file := req.Get("file")
	board := req.Get("board").String()
	locales := jsStrings(req.Get("locales"))
	words := jsStrings(req.Get("words"))
	full := req.Get("full").Truthy()
	op := req.Get("op").String()
	localesKey := strings.Join(locales, ",")

	var (
		fsys      extract.FS
		info      extract.SourceInfo
		wordsOnly bool
		cached    *extract.Recording
		ahead     = amazonWords // what a list stages ahead
	)
	listID := req.Get("list")
	fromList := op == "stream" && listed.id != 0 && listID.Type() == js.TypeNumber && listID.Int() == listed.id &&
		listed.board == board && listed.locales == localesKey && listed.full == full
	if fromList {
		// The file listed, as the worker holds it.
		file = listed.file
	}
	if fromList && listed.rec.Holds(words) {
		cached, info = listed.rec, listed.info
		wordsOnly = !full
	} else {
		openWords := words
		if op == "list" {
			openWords = amazonWords
		}
		src := newBlobReader(file)
		var err error
		fsys, info, err = extract.OpenSystemWords(src, src.size, extract.DefaultLimits(), nil, openWords)
		if op == "list" && info.Kind == extract.SourceAssistModels && errors.Is(err, extract.ErrLimit) {
			// More sets than are held at once (several languages): only listed, and read when ticked.
			ahead = nil
			fsys, info, err = extract.OpenSystemWords(src, src.size, extract.DefaultLimits(), nil, nil)
		}
		if err != nil {
			postError(err)
			return
		}
		if wordsOnly, err = extract.CheckBoardWords(info, board); err != nil {
			postError(err)
			return
		}
	}
	if fsys != nil && !wordsOnly && !extract.HoldsEngine(fsys) {
		// A word file for this model: wake words alone, as from another model's file.
		wordsOnly = true
		if op == "stream" && full {
			postError(errNoEngine)
			return
		}
	}
	if op == "stream" && full && wordsOnly {
		// Amazon's engine only from a file for this device's own model.
		postError(extract.CheckBoard(info, board))
		return
	}
	switch op {
	case "list":
		listed.id, listed.rec, listed.file = 0, nil, js.Undefined()
		lists++
		rec := &extract.Recording{}
		stage := extract.StageStreamWordsOnly
		if full && !wordsOnly {
			stage = extract.StageStreamWords
		}
		staged, err := stage(fsys, rec, locales, ahead, recordLimits())
		if err != nil {
			// Staging ahead is a speedup only: the words are still listed, and read when ticked.
			rec = nil
			staged, err = extract.StageStreamWordsOnly(fsys, discard{}, locales, nil, extract.DefaultStageLimits())
			if err != nil {
				postError(err)
				return
			}
		} else {
			rec.Staged = staged
			listed.id, listed.file, listed.board, listed.locales, listed.full, listed.info, listed.rec =
				lists, file, board, localesKey, full && !wordsOnly, info, rec
		}
		found := []any{} // each word and the languages the file has it in, the one it is copied in first
		for _, w := range staged.Found.Words() {
			locales := []any{}
			for _, l := range staged.Found[w] {
				locales = append(locales, l)
			}
			found = append(found, map[string]any{"word": w, "locales": locales})
		}
		post(map[string]any{"op": "list", "list": listed.id, "device": info.Device, "build": info.Build, "found": found, "own": !wordsOnly, "engine": !wordsOnly})
	case "stream":
		var buf bytes.Buffer
		sw := extractproto.NewStreamWriter(&buf)
		if err := sw.WriteHeader(extractproto.Header{
			Kind:        string(info.Kind),
			Device:      info.Device,
			OTADevice:   info.OTADevice,
			Build:       info.Build,
			DisplayID:   info.DisplayID,
			Fingerprint: info.Fingerprint,
			SystemRoot:  info.SystemRoot,
			Incremental: info.Incremental,
		}); err != nil {
			postError(err)
			return
		}
		var (
			staged extract.Staged
			err    error
		)
		if cached != nil {
			// Over the copy's limit as listed, the regional variants of Alexa that do not fit are left
			// out of the recording (#866), and what must go over it is refused from the recording: the
			// file is not read a second time for either (#1066).
			staged, err = extract.ReplayOrStage(cached, sw, words, extract.DefaultStageLimits(), func() (extract.Staged, error) {
				src := newBlobReader(file)
				again, _, err := extract.OpenSystemWords(src, src.size, extract.DefaultLimits(), nil, words)
				if err != nil {
					return extract.Staged{}, err
				}
				stage := extract.StageStreamWordsOnly
				if full {
					stage = extract.StageStreamWords
				}
				return stage(again, sw, locales, words, extract.DefaultStageLimits())
			})
		} else {
			stage := extract.StageStreamWordsOnly
			if full {
				stage = extract.StageStreamWords
			}
			staged, err = stage(fsys, sw, locales, words, extract.DefaultStageLimits())
		}
		if err != nil {
			postError(err)
			return
		}
		if err := sw.WriteEnd(extractproto.End{
			ErrKind:    extractproto.ErrKindOK,
			Files:      staged.Files,
			Libs:       staged.Libs,
			ModelFiles: staged.ModelFiles,
			Bytes:      staged.Bytes,
			Locales:    staged.Locales,
			Words:      staged.Words,
			Found:      staged.Found,
			WordsOnly:  !full,
		}); err != nil {
			postError(err)
			return
		}
		data := js.Global().Get("Uint8Array").New(buf.Len())
		js.CopyBytesToJS(data, buf.Bytes())
		got := make([]any, len(staged.Words))
		for i, w := range staged.Words {
			got[i] = w
		}
		post(map[string]any{"op": "stream", "data": data, "words": got})
	default:
		post(map[string]any{"op": "error", "kind": "unreadable", "msg": "unknown op"})
	}
}

// discard is a StageSink that keeps nothing: the list pass only finds the words.
type discard struct{}

func (discard) Mkdir(string, fs.FileMode) error { return nil }
func (discard) WriteFile(_ string, _ fs.FileMode, _ int64, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

// blobReader reads the owner's File in the worker with FileReaderSync, a block at a time, keeping
// the last few blocks: the readers ask for small pieces, often again.
type blobReader struct {
	file     js.Value
	frs      js.Value
	size     int64
	blocks   map[int64][]byte
	order    []int64
	read     int64
	lastPost time.Time
}

const (
	blockSize  = 4 << 20
	keepBlocks = 16
)

func newBlobReader(file js.Value) *blobReader {
	return &blobReader{
		file:   file,
		frs:    js.Global().Get("FileReaderSync").New(),
		size:   int64(file.Get("size").Float()),
		blocks: map[int64][]byte{},
	}
}

func (b *blobReader) block(n int64) ([]byte, error) {
	if data, ok := b.blocks[n]; ok {
		return data, nil
	}
	start := n * blockSize
	end := min(start+blockSize, b.size)
	if start >= end {
		return nil, io.EOF
	}
	buf := b.frs.Call("readAsArrayBuffer", b.file.Call("slice", float64(start), float64(end)))
	arr := js.Global().Get("Uint8Array").New(buf)
	data := make([]byte, arr.Get("length").Int())
	js.CopyBytesToGo(data, arr)
	if len(b.order) >= keepBlocks {
		delete(b.blocks, b.order[0])
		b.order = b.order[1:]
	}
	b.blocks[n] = data
	b.order = append(b.order, n)
	b.read += int64(len(data))
	if time.Since(b.lastPost) > 500*time.Millisecond {
		b.lastPost = time.Now()
		post(map[string]any{"op": "progress", "read": float64(b.read)})
	}
	return data, nil
}

func (b *blobReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	n := 0
	for n < len(p) {
		pos := off + int64(n)
		if pos >= b.size {
			return n, io.EOF
		}
		data, err := b.block(pos / blockSize)
		if err != nil {
			return n, err
		}
		in := pos % blockSize
		if in >= int64(len(data)) {
			return n, io.EOF
		}
		n += copy(p[n:], data[in:])
	}
	return n, nil
}
