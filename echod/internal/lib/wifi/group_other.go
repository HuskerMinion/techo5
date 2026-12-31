//go:build !unix

package wifi

import "os/exec"

// ownGroup does nothing here: the device is Linux, and only tools that share the package build elsewhere.
func ownGroup(*exec.Cmd) {}
