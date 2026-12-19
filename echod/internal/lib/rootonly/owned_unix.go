//go:build unix

package rootonly

import (
	"os"
	"syscall"
)

func owned(st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(sys.Uid) == Owner && st.Mode().Perm()&0o022 == 0
}
