package polarui

import "github.com/HuskerMinion/techo5/echod/internal/config"

// Polar's screen speaks English and Italian: Italian when Screen language is Italiano.
func lang() string {
	if config.Get().Screen.Language == "it" {
		return "it"
	}
	return "en"
}

// word is a label in the screen's language.
func word(english, italian string) string {
	if lang() == "it" {
		return italian
	}
	return english
}
