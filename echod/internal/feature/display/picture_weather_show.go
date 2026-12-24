//go:build !dot && !spot

package display

// picturesAlone: the Show moves the weather over a picture alone between its whole frames, so it has to
// know that nothing else was drawn there.
const picturesAlone = true
