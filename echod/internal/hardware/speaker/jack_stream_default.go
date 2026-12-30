//go:build panel || !(dot && cannoli && brownie && !laser)

package speaker

// jackFormatFor is nil on boards without a separate PCM stream for the 3.5 mm jack in OutputBoth.
func jackFormatFor(Output) *jackStream { return nil }
