//go:build !dot && !panel

package video

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rootonly"
)

// The tests run as somebody other than root: the folder lib/ownca makes for its bundle passes as root's
// would.
func init() { rootonly.Owner = os.Getuid() }
