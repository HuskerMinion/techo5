//go:build !dot

package display

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// characterLinesBy supplies break opportunities for an oversized Japanese token.
// Latin words keep their existing space/hyphen wrapping. Combining marks stay
// with their base character, including decomposed Japanese dakuten.
//
// measure gives a string's width as drawn: the plain width, or that of text drawn with extra spacing
// between clusters (wrapSpaced).
func characterLinesBy(measure func(string) int, word string, width int) []string {
	japanese := false
	for _, c := range word {
		if unicode.In(c, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			japanese = true
			break
		}
	}
	if !japanese || measure(word) <= width {
		return nil
	}
	var lines []string
	start, prev, ok := 0, 0, 0 // ok: the last cut between Japanese characters, or at either end of a run
	var before rune
	for i, c := range word {
		if i > start && !unicode.IsMark(c) && measure(word[start:i+len(string(c))]) > width {
			// A closing mark (。、」) never starts a line: the character before it goes down with it, and
			// before a run of them (。」) the character before the whole run, where the line keeps anything.
			cut := i
			if strings.ContainsRune(noLineStart, c) {
				cut = closingCut(word, start, i)
				if cut <= start && prev > start {
					cut = prev
				} else if cut <= start {
					cut = i
				}
			}
			// Nor is a Latin word or a number (6053, Assistant) cut in two, where there is a cut before it.
			if l, _ := utf8.DecodeLastRuneInString(word[:cut]); ok > start && ok < cut && !japaneseRune(l) {
				if f, _ := utf8.DecodeRuneInString(word[cut:]); !japaneseRune(f) {
					cut = ok
				}
			}
			lines = append(lines, word[start:cut])
			start = cut
		}
		if i > 0 && !unicode.IsMark(c) && (japaneseRune(before) || japaneseRune(c)) && !strings.ContainsRune(noLineStart, c) {
			ok = i
		}
		if !unicode.IsMark(c) {
			prev = i
		}
		before = c
	}
	return append(lines, word[start:])
}

// closingCut is where to cut word before i, where a closing mark would start the next line: at the
// start of the character before the closing marks that end at i (and their combining marks), so it
// goes down with them. start when the line holds nothing else.
func closingCut(word string, start, i int) int {
	j := i
	for j > start {
		r, n := utf8.DecodeLastRuneInString(word[start:j])
		j -= n
		if !unicode.IsMark(r) && !strings.ContainsRune(noLineStart, r) {
			return j
		}
	}
	return start
}

// japaneseRune is whether c is Japanese: kana, kanji, Japanese punctuation or a full-width form.
func japaneseRune(c rune) bool {
	return unicode.In(c, unicode.Han, unicode.Hiragana, unicode.Katakana) ||
		(c >= 0x3000 && c <= 0x303f) || (c >= 0xff00 && c <= 0xffef)
}

// runOnBy is how many bytes of word, a Japanese run too wide for a line of its own, still fit after
// line and a space: cut only where a Japanese character begins or ends, never inside a Latin word,
// before a combining mark or before a closing mark, as measure gives widths (see characterLinesBy).
// 0 when none does.
func runOnBy(measure func(string) int, line, word string, width int) int {
	best := 0
	var prev rune
	for i, c := range word {
		if i > 0 && (japaneseRune(prev) || japaneseRune(c)) && !unicode.IsMark(c) && !strings.ContainsRune(noLineStart, c) {
			if measure(line+" "+word[:i]) > width {
				break
			}
			best = i
		}
		prev = c
	}
	return best
}

// noLineStart is the punctuation Japanese text keeps off the start of a line.
const noLineStart = "。、，．）」』】！？・ー…"

// wrapBy breaks s into lines no wider than maxW as measured by measure. It breaks on spaces, and a
// Japanese run, which has none, is cut between its characters the way wrapLines cuts it, so a reply
// in Japanese does not run off the edge as one giant word. Text without Japanese wraps on spaces
// alone, and a single Latin word wider than the line is left to overflow rather than split.
func wrapBy(measure func(string) int, s string, maxW int) []string {
	var lines []string
	var line string
	for _, word := range strings.Fields(s) {
		if parts := characterLinesBy(measure, word, maxW); len(parts) > 0 {
			if line != "" {
				// The run goes on from the words before it as far as the line has room.
				if n := runOnBy(measure, line, word, maxW); n > 0 {
					line, word = line+" "+word[:n], word[n:]
					if parts = characterLinesBy(measure, word, maxW); len(parts) == 0 {
						lines = append(lines, line)
						line = word
						continue
					}
				}
				lines = append(lines, line)
			}
			lines = append(lines, parts[:len(parts)-1]...)
			line = parts[len(parts)-1]
			continue
		}
		try := word
		if line != "" {
			try = line + " " + word
		}
		if line != "" && measure(try) > maxW {
			if n := runOnBy(measure, line, word, maxW); n > 0 {
				line, word = line+" "+word[:n], word[n:]
			}
			lines = append(lines, line)
			line = word
			continue
		}
		line = try
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
