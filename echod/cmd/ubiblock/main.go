//go:build linux

// Command ubiblock is cmd/internal/ubiblock on its own, for a unit that has no TECHO5 echod to run it
// from: techo5-dot's install-cannoli.py reads slot A's Fire OS build through it from TWRP, and its
// cannoli-boot-default.py copies it over to a TECHO5 whose own has no update. The Echo Dot 5th gen's
// root filesystem runs the one inside echod instead (cmd/internal/multicall), through a hard link named
// ubiblock.
package main

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/cmd/internal/ubiblock"
)

func main() { os.Exit(ubiblock.Main(os.Args[1:], os.Stderr)) }
