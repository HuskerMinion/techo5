//go:build linux && dot

package multicall

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/cmd/internal/btbridge"
	"github.com/HuskerMinion/techo5/echod/cmd/internal/ubiblock"
)

// carried is the Echo Dots' programs: btbridge on the boards that bridge /dev/stpbt to hci0 (the Echo
// Pop's root filesystem has no link to it: its hci0 is native), ubiblock on the Echo Dot 5th gen.
func carried() map[string]Main {
	m := map[string]Main{
		"btbridge": btbridge.Main,
		"ubiblock": func(args []string) int { return ubiblock.Main(args, os.Stderr) },
	}
	addBoardPrograms(m)
	return m
}
