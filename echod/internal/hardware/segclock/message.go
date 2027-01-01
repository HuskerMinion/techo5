package segclock

// Words on the dot matrix. A message narrower than the matrix is centered; a wider one is scrolled by
// whoever shows it, a column at a time (Face.Shift).
//
// The letter shapes are graetzu's, from techo5-cheesecake (MIT), https://github.com/graetzu/techo5-cheesecake.

import "unicode"

// glyph is a character up to five LEDs wide: a row to a byte, the left LED the highest bit of the width.
type glyph struct {
	width int
	rows  [matrixRows]uint8
}

// SpeakerSign is the character drawn as a loudspeaker, for the volume.
const SpeakerSign = '\U0001F50A'

var messageFont = map[rune]glyph{
	' ': {2, [matrixRows]uint8{}},
	'0': {3, [matrixRows]uint8{0b111, 0b101, 0b101, 0b101, 0b111}},
	'1': {3, [matrixRows]uint8{0b010, 0b110, 0b010, 0b010, 0b111}},
	'2': {3, [matrixRows]uint8{0b111, 0b001, 0b111, 0b100, 0b111}},
	'3': {3, [matrixRows]uint8{0b111, 0b001, 0b111, 0b001, 0b111}},
	'4': {3, [matrixRows]uint8{0b101, 0b101, 0b111, 0b001, 0b001}},
	'5': {3, [matrixRows]uint8{0b111, 0b100, 0b111, 0b001, 0b111}},
	'6': {3, [matrixRows]uint8{0b111, 0b100, 0b111, 0b101, 0b111}},
	'7': {3, [matrixRows]uint8{0b111, 0b001, 0b010, 0b010, 0b010}},
	'8': {3, [matrixRows]uint8{0b111, 0b101, 0b111, 0b101, 0b111}},
	'9': {3, [matrixRows]uint8{0b111, 0b101, 0b111, 0b001, 0b111}},
	'A': {3, [matrixRows]uint8{0b010, 0b101, 0b111, 0b101, 0b101}},
	'B': {3, [matrixRows]uint8{0b110, 0b101, 0b110, 0b101, 0b110}},
	'C': {3, [matrixRows]uint8{0b011, 0b100, 0b100, 0b100, 0b011}},
	'D': {3, [matrixRows]uint8{0b110, 0b101, 0b101, 0b101, 0b110}},
	'E': {3, [matrixRows]uint8{0b111, 0b100, 0b110, 0b100, 0b111}},
	'F': {3, [matrixRows]uint8{0b111, 0b100, 0b110, 0b100, 0b100}},
	'G': {3, [matrixRows]uint8{0b011, 0b100, 0b101, 0b101, 0b011}},
	'H': {3, [matrixRows]uint8{0b101, 0b101, 0b111, 0b101, 0b101}},
	'I': {3, [matrixRows]uint8{0b111, 0b010, 0b010, 0b010, 0b111}},
	'J': {3, [matrixRows]uint8{0b001, 0b001, 0b001, 0b101, 0b010}},
	'K': {3, [matrixRows]uint8{0b101, 0b101, 0b110, 0b101, 0b101}},
	'L': {3, [matrixRows]uint8{0b100, 0b100, 0b100, 0b100, 0b111}},
	'M': {5, [matrixRows]uint8{0b10001, 0b11011, 0b10101, 0b10001, 0b10001}},
	'N': {4, [matrixRows]uint8{0b1001, 0b1101, 0b1011, 0b1001, 0b1001}},
	'O': {3, [matrixRows]uint8{0b010, 0b101, 0b101, 0b101, 0b010}},
	'P': {3, [matrixRows]uint8{0b110, 0b101, 0b110, 0b100, 0b100}},
	'Q': {4, [matrixRows]uint8{0b0110, 0b1001, 0b1001, 0b1010, 0b0101}},
	'R': {3, [matrixRows]uint8{0b110, 0b101, 0b110, 0b101, 0b101}},
	'S': {3, [matrixRows]uint8{0b011, 0b100, 0b010, 0b001, 0b110}},
	'T': {3, [matrixRows]uint8{0b111, 0b010, 0b010, 0b010, 0b010}},
	'U': {3, [matrixRows]uint8{0b101, 0b101, 0b101, 0b101, 0b111}},
	'V': {3, [matrixRows]uint8{0b101, 0b101, 0b101, 0b101, 0b010}},
	'W': {5, [matrixRows]uint8{0b10001, 0b10001, 0b10101, 0b11011, 0b10001}},
	'X': {3, [matrixRows]uint8{0b101, 0b101, 0b010, 0b101, 0b101}},
	'Y': {3, [matrixRows]uint8{0b101, 0b101, 0b010, 0b010, 0b010}},
	'Z': {3, [matrixRows]uint8{0b111, 0b001, 0b010, 0b100, 0b111}},
	'Ä': {3, [matrixRows]uint8{0b101, 0b000, 0b111, 0b101, 0b101}},
	'Ö': {3, [matrixRows]uint8{0b101, 0b000, 0b111, 0b101, 0b111}},
	'Ü': {3, [matrixRows]uint8{0b101, 0b000, 0b101, 0b101, 0b111}},
	'ß': {3, [matrixRows]uint8{0b010, 0b101, 0b110, 0b101, 0b110}},
	':': {1, [matrixRows]uint8{0, 1, 0, 1, 0}},
	'.': {1, [matrixRows]uint8{0, 0, 0, 0, 1}},
	',': {2, [matrixRows]uint8{0, 0, 0, 0b01, 0b10}},
	'-': {3, [matrixRows]uint8{0, 0, 0b111, 0, 0}},
	'+': {3, [matrixRows]uint8{0, 0b010, 0b111, 0b010, 0}},
	'!': {1, [matrixRows]uint8{1, 1, 1, 0, 1}},
	'?': {3, [matrixRows]uint8{0b110, 0b001, 0b010, 0b000, 0b010}},
	'/': {3, [matrixRows]uint8{0b001, 0b001, 0b010, 0b100, 0b100}},
	'%': {3, [matrixRows]uint8{0b101, 0b001, 0b010, 0b100, 0b101}},
	'°': {2, [matrixRows]uint8{0b11, 0b11, 0, 0, 0}},
	'=': {3, [matrixRows]uint8{0, 0b111, 0, 0b111, 0}},
	'(': {2, [matrixRows]uint8{0b01, 0b10, 0b10, 0b10, 0b01}},
	')': {2, [matrixRows]uint8{0b10, 0b01, 0b01, 0b01, 0b10}},
	'<': {3, [matrixRows]uint8{0b001, 0b010, 0b100, 0b010, 0b001}},
	'>': {3, [matrixRows]uint8{0b100, 0b010, 0b001, 0b010, 0b100}},
	'♥': {5, [matrixRows]uint8{0b01010, 0b11111, 0b11111, 0b01110, 0b00100}},

	SpeakerSign: {3, [matrixRows]uint8{0b001, 0b111, 0b111, 0b111, 0b001}},
}

// messageColumns is s as columns of LEDs, the top LED the lowest bit, with a dark column between
// characters. Letters are drawn as capitals, and a character with no shape as a space.
func messageColumns(s string) []uint8 {
	var cols []uint8
	for i, r := range []rune(s) {
		if r != 'ß' {
			r = unicode.ToUpper(r)
		}
		g, ok := messageFont[r]
		if !ok {
			g = messageFont[' ']
		}
		if i > 0 {
			cols = append(cols, 0)
		}
		for x := range g.width {
			var col uint8
			for row, bits := range g.rows {
				if bits&(1<<(g.width-1-x)) != 0 {
					col |= 1 << row
				}
			}
			cols = append(cols, col)
		}
	}
	return cols
}

// ScrollSteps is how many shifts take s across the matrix, from just off its right edge to just gone off
// its left; 0 for a message that fits and so holds still.
func ScrollSteps(s string) int {
	n := len(messageColumns(s))
	if n <= matrixCols {
		return 0
	}
	return matrixCols + n
}

// messageAt is the column of s to show in each column of the matrix, shift steps into its scroll.
func messageAt(s string, shift int) [matrixCols]uint8 {
	var out [matrixCols]uint8
	cols := messageColumns(s)
	// The matrix column the message's first column is in.
	at := (matrixCols - len(cols)) / 2
	if steps := ScrollSteps(s); steps > 0 {
		at = matrixCols - shift%steps
	}
	for i, col := range cols {
		if x := at + i; x >= 0 && x < matrixCols {
			out[x] = col
		}
	}
	return out
}
