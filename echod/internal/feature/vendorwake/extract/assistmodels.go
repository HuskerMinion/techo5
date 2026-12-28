package extract

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
)

// echo-dot-assist (github.com/Gamer92000/echo-dot-assist, "Models on file") saves an Echo's models as one
// plain tar: hassmic-models.json first, which lists each model's id and files, then each model's files in a
// folder named after its id ("wake:computer-en-GB" is wake/computer-en-GB/). Somebody who has such a file can
// add its Amazon wake words here (techo5-dot#127). Only those sets are read: not Alexa, which a device takes
// with the engine from its own Fire OS, and not its other models. The file never gives an engine.

const (
	assistModelsName = "hassmic-models.json"
	assistMaxList    = 1 << 20
	assistMaxEntries = 4096
	// The export of every Amazon word is about 55 MB; a file this much larger is something else.
	assistMaxFile = 1 << 30
)

var (
	assistWakeID   = regexp.MustCompile(`^wake:([a-z0-9_]{1,32})-([a-z]{2}-[A-Z]{2})$`)
	assistFileName = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9_.-]{0,62}/){0,2}[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	assistModel    = regexp.MustCompile(`\(([a-z0-9_]{1,32})\)$`)
)

type assistList struct {
	Version   int    `json:"hassmic_models"`
	Model     string `json:"model"`
	Artifacts []struct {
		ID    string `json:"id"`
		Files []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"files"`
	} `json:"artifacts"`
}

// openAssistModels reads r as an echo-dot-assist models file into the layout of a Fire OS system, holding
// each word's pryon.manifest and, of the words asked for, every file. ok is false when it is not one.
func openAssistModels(r io.ReaderAt, size int64, lim Limits, words []string) (fsys FS, info SourceInfo, ok bool, err error) {
	if size > assistMaxFile {
		return nil, SourceInfo{}, false, nil
	}
	// The list is the first file as saved. A file unpacked and packed again may hold it in a folder.
	tr := tar.NewReader(io.NewSectionReader(r, 0, size))
	var base string
	var list assistList
	for {
		hdr, err := tr.Next()
		if err != nil {
			return nil, SourceInfo{}, false, nil
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		norm, comps, err := twrpNormalizePath(hdr.Name, lim.MaxDepth)
		if err != nil || hdr.Typeflag != tar.TypeReg || len(comps) == 0 || len(comps) > 2 || comps[len(comps)-1] != assistModelsName {
			return nil, SourceInfo{}, false, nil
		}
		if hdr.Size > assistMaxList {
			return nil, SourceInfo{}, true, fmt.Errorf("%w: %s is %d bytes", ErrLimit, assistModelsName, hdr.Size)
		}
		data, err := twrpReadExact(tr, hdr.Size)
		if err != nil {
			return nil, SourceInfo{}, true, err
		}
		if err := json.Unmarshal(data, &list); err != nil || list.Version != 1 {
			return nil, SourceInfo{}, true, fmt.Errorf("%w: %s is not a list this reads", ErrFormat, assistModelsName)
		}
		base = strings.TrimSuffix(norm, assistModelsName)
		break
	}

	info = SourceInfo{Kind: SourceAssistModels}
	if m := assistModel.FindStringSubmatch(list.Model); m != nil {
		info.Device = m[1]
	}

	// want is each file of the word sets by its path in the tar.
	type wanted struct {
		locale, word, name string
		size               int64
	}
	want := map[string]wanted{}
	locales := map[string][]string{} // by word
	for _, a := range list.Artifacts {
		m := assistWakeID.FindStringSubmatch(a.ID)
		if m == nil {
			continue
		}
		word, locale := strings.ToUpper(m[1]), m[2]
		if word == keywords.Alexa || !keywords.ValidWord(word) || slices.Contains(locales[word], locale) {
			continue
		}
		dir := base + strings.Replace(a.ID, ":", "/", 1) + "/"
		for _, f := range a.Files {
			if !assistFileName.MatchString(f.Name) || f.Size < 0 || f.Size > lim.MaxFileSize {
				return nil, info, true, fmt.Errorf("%w: %s lists %s", ErrFormat, safeDisplayValue(a.ID), safeDisplayValue(f.Name))
			}
			if _, twice := want[dir+f.Name]; twice || len(want) >= assistMaxEntries {
				return nil, info, true, fmt.Errorf("%w: %s lists too many files, or one twice", ErrFormat, safeDisplayValue(a.ID))
			}
			want[dir+f.Name] = wanted{locale, word, f.Name, f.Size}
		}
		locales[word] = append(locales[word], locale)
	}

	root := &twrpNode{name: ".", mode: fs.ModeDir | 0o755}
	put := func(w wanted, blob *twrpBlob) error {
		cur := root
		comps := strings.Split(keywords.Dir{Locale: w.locale, Word: w.word}.Path()+"/"+w.name, "/")
		for _, c := range comps[:len(comps)-1] {
			next := cur.children[c]
			if next == nil {
				next = &twrpNode{name: c, mode: fs.ModeDir | 0o755}
				cur.setChild(c, next)
			} else if !next.mode.IsDir() {
				return fmt.Errorf("%w: %s is a file and a folder", ErrFormat, safeDisplayValue(c))
			}
			cur = next
		}
		c := comps[len(comps)-1]
		if cur.children[c] != nil {
			return fmt.Errorf("%w: %s is a file and a folder", ErrFormat, safeDisplayValue(c))
		}
		cur.setChild(c, &twrpNode{name: c, mode: 0o644, blob: blob})
		return nil
	}

	left := lim.MaxMetadata
	for entries := 0; len(want) > 0; entries++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, info, true, fmt.Errorf("%w: the models file is damaged or cut short", ErrFormat)
		}
		if entries >= assistMaxEntries {
			return nil, info, true, fmt.Errorf("%w: more than %d files", ErrLimit, assistMaxEntries)
		}
		norm, _, err := twrpNormalizePath(hdr.Name, lim.MaxDepth)
		if err != nil {
			return nil, info, true, err
		}
		w, listed := want[norm]
		if !listed {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size != w.size {
			return nil, info, true, fmt.Errorf("%w: %s is not the file listed", ErrFormat, safeDisplayValue(norm))
		}
		delete(want, norm)
		if w.name != "pryon.manifest" && !slices.Contains(words, w.word) {
			continue
		}
		if left -= hdr.Size; left < 0 {
			return nil, info, true, fmt.Errorf("%w: the words hold more than %d bytes", ErrLimit, lim.MaxMetadata)
		}
		data, err := twrpReadExact(tr, hdr.Size)
		if err != nil {
			return nil, info, true, err
		}
		blob := &twrpBlob{data: data, refs: 1}
		if err := put(w, blob); err != nil {
			return nil, info, true, err
		}
		// Every device looks for a word in its own language and then in US English. Such a file holds the
		// one English its Echo had, so that one stands in where it has no US English of the word.
		if strings.HasPrefix(w.locale, "en-") && w.locale == firstEnglish(locales[w.word]) {
			w.locale = keywords.Required
			if err := put(w, blob); err != nil {
				return nil, info, true, err
			}
		}
	}
	for p := range want {
		return nil, info, true, fmt.Errorf("%w: the models file lacks %s", ErrFormat, safeDisplayValue(p))
	}
	return &twrpFS{root: root, lim: lim}, info, true, nil
}

// firstEnglish is the locale that stands in for US English among a word's: the first other English one, or ""
// when US English is there.
func firstEnglish(locales []string) string {
	if slices.Contains(locales, keywords.Required) {
		return ""
	}
	for _, l := range locales {
		if strings.HasPrefix(l, "en-") {
			return l
		}
	}
	return ""
}
