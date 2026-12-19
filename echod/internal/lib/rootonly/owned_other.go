//go:build !unix

package rootonly

import "os"

// owned has no owner to read on a system without Unix file owners, so nothing there counts as root's.
// The daemon never runs on one; this only lets the tools that share its packages (mkcatalog, run on the
// owner's Windows computer to sign the add-on catalog) build there.
func owned(os.FileInfo) bool { return false }
