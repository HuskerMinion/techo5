//go:build !(dot && cannoli && brownie && laser)

package seccheck

// boardTCPPort is a port only this board serves: none here.
func boardTCPPort(int) bool { return false }
