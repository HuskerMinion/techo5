//go:build !dot && !spot

package display

import (
	"strings"
	"sync"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
)

// wrapSpacedKey identifies one cached wrapped reply in RAM.
type wrapSpacedKey struct {
	text    string
	face    font.Face
	maxW    int
	spacing int
}

// maxWrapSpacedCache bounds how many wrapped line lists are kept in RAM at once.
const maxWrapSpacedCache = 32

var wrapSpacedCache struct {
	mu    sync.Mutex
	gen   uint64
	lines map[wrapSpacedKey][]string
}

// wrapSpaced breaks s into lines no wider than maxW with spacing extra pixels between clusters,
// caching the result per (text, face, maxW, spacing) so an unchanged reply is not rewrapped each
// frame. Callers must treat the returned slice as read-only.
func (r *paint) wrapSpaced(face font.Face, s string, maxW, spacing int) []string {
	if face == nil || s == "" {
		return nil
	}
	if spacing < 0 {
		spacing = 0
	}
	gen := fonts.Generation()
	k := wrapSpacedKey{text: s, face: face, maxW: maxW, spacing: spacing}
	wrapSpacedCache.mu.Lock()
	if wrapSpacedCache.gen == gen {
		if cached, ok := wrapSpacedCache.lines[k]; ok {
			wrapSpacedCache.mu.Unlock()
			return cached
		}
	}
	wrapSpacedCache.mu.Unlock()

	var lines []string
	if spacing == 0 {
		lines = r.wrap(face, s, maxW)
	} else {
		var line string
		for _, word := range strings.Fields(s) {
			try := word
			if line != "" {
				try = line + " " + word
			}
			if line != "" && r.widthSpaced(face, try, spacing) > maxW {
				lines = append(lines, line)
				line = word
				continue
			}
			line = try
		}
		if line != "" {
			lines = append(lines, line)
		}
	}

	wrapSpacedCache.mu.Lock()
	if wrapSpacedCache.gen != gen || wrapSpacedCache.lines == nil || len(wrapSpacedCache.lines) >= maxWrapSpacedCache {
		wrapSpacedCache.lines = map[wrapSpacedKey][]string{}
		wrapSpacedCache.gen = gen
	}
	wrapSpacedCache.lines[k] = lines
	wrapSpacedCache.mu.Unlock()
	return lines
}
