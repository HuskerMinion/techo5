//go:build linux

// Command btbridge is cmd/internal/btbridge on its own: the Echo Dot 5th gen's rescue Bluetooth payload
// and the Echo Shows carry it so. The Echo Dots' root filesystems run the one inside echod instead
// (cmd/internal/multicall), through a hard link named btbridge.
package main

import (
	"os"

	"github.com/HuskerMinion/techo5/echod/cmd/internal/btbridge"
)

func main() { os.Exit(btbridge.Main(os.Args[1:])) }
