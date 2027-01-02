// Package tokens says about how many tokens a text is to a model, with no tokenizer: a provider counts
// what a session opens with in tokens, and a tokenizer's words are megabytes the device does not carry.
//
// It is an estimate, and no more than one: more often over than under, since a session taken for smaller
// than it is would be the worse mistake. Against OpenAI's o200k_base it came out between 1 % under
// (Japanese) and 35 % over (English) on the samples in the test, about even for Chinese, with German,
// French, Russian and a function's JSON in between. A provider's own tokenizer, and how it writes a
// function down before it counts it, can differ again: what it says it counted is the number to trust.
package tokens

// wide is the first of the characters that are most of a token each: the scripts written without spaces
// (Chinese, Japanese, Korean) and everything after them. A character before it is one of a word's several.
const wide = 0x2E80

// A character from wide up counts 0.75 token and any other 1/3.5, which is 21 and 8 of per.
const (
	per      = 28
	perWide  = 21
	perOther = 8
)

// About is about how many tokens s is, rounded up. Characters are counted, not bytes: an umlaut or a
// Cyrillic letter is one.
func About(s string) int {
	n := 0
	for _, r := range s {
		if r >= wide {
			n += perWide
		} else {
			n += perOther
		}
	}
	return (n + per - 1) / per
}
