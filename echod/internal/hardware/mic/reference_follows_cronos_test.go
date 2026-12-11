//go:build !dot && !spot && !panel

package mic

// pairedFollowsWithCardRef is what boardReferenceFollows says with the card's reference open: only a
// paired capture has one here, and the boards read plainly take the software reference.
func pairedFollowsWithCardRef() bool { return paired() }
