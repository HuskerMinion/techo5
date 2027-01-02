package segclock

// Styles are the digits the dot matrix can have, by the name Home Assistant shows and the settings keep.
// The first is the default.
var Styles = []string{"Rounded", "Square", "Slim", "Bold"}

// styleDigits is 0 to 9 of each style but the default, which is matrixFont. Every digit is four LEDs wide
// at most, so the cells and the colon stay where they are; what is not a digit looks the same in all.
//
// Square is josha145's, from https://github.com/HuskerMinion/techo5/issues/1504.
var styleDigits = map[string][10][matrixRows]uint8{
	"Square": {
		{0b1111, 0b1001, 0b1001, 0b1001, 0b1111},
		{0b0001, 0b0001, 0b0001, 0b0001, 0b0001},
		{0b1111, 0b0001, 0b1111, 0b1000, 0b1111},
		{0b1111, 0b0001, 0b0111, 0b0001, 0b1111},
		{0b1001, 0b1001, 0b1111, 0b0001, 0b0001},
		{0b1111, 0b1000, 0b1111, 0b0001, 0b1111},
		{0b1111, 0b1000, 0b1111, 0b1001, 0b1111},
		{0b1111, 0b0001, 0b0001, 0b0001, 0b0001},
		{0b1111, 0b1001, 0b1111, 0b1001, 0b1111},
		{0b1111, 0b1001, 0b1111, 0b0001, 0b1111},
	},
	"Slim": {
		{0b0111, 0b0101, 0b0101, 0b0101, 0b0111},
		{0b0010, 0b0110, 0b0010, 0b0010, 0b0111},
		{0b0111, 0b0001, 0b0111, 0b0100, 0b0111},
		{0b0111, 0b0001, 0b0011, 0b0001, 0b0111},
		{0b0101, 0b0101, 0b0111, 0b0001, 0b0001},
		{0b0111, 0b0100, 0b0111, 0b0001, 0b0111},
		{0b0111, 0b0100, 0b0111, 0b0101, 0b0111},
		{0b0111, 0b0001, 0b0010, 0b0010, 0b0010},
		{0b0111, 0b0101, 0b0111, 0b0101, 0b0111},
		{0b0111, 0b0101, 0b0111, 0b0001, 0b0111},
	},
	"Bold": {
		{0b1111, 0b1101, 0b1101, 0b1101, 0b1111},
		{0b0110, 0b1110, 0b0110, 0b0110, 0b1111},
		{0b1111, 0b0011, 0b1111, 0b1100, 0b1111},
		{0b1111, 0b0011, 0b0111, 0b0011, 0b1111},
		{0b1101, 0b1101, 0b1111, 0b0011, 0b0011},
		{0b1111, 0b1100, 0b1111, 0b0011, 0b1111},
		{0b1111, 0b1100, 0b1111, 0b1101, 0b1111},
		{0b1111, 0b0011, 0b0011, 0b0110, 0b0110},
		{0b1111, 0b1101, 0b1111, 0b1101, 0b1111},
		{0b1111, 0b1101, 0b1111, 0b0011, 0b1111},
	},
}

// StyleOf is name when it is one of Styles, else the default: nothing saved yet, or a name from another
// version.
func StyleOf(name string) string {
	if _, ok := styleDigits[name]; ok {
		return name
	}
	return Styles[0]
}

// digitShape is a character in a style.
func digitShape(r rune, style string) [matrixRows]uint8 {
	if digits, ok := styleDigits[style]; ok && r >= '0' && r <= '9' {
		return digits[r-'0']
	}
	return matrixFont[r]
}
