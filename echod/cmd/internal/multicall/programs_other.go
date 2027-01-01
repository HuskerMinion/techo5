//go:build !(linux && dot)

package multicall

// carried is none: the Echo Shows and the Spot run btbridge on its own (cmd/btbridge) and have no
// ubiblock.
func carried() map[string]Main { return map[string]Main{} }
