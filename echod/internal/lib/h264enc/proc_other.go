//go:build !linux

package h264enc

import "os/exec"

func confine(cmd *exec.Cmd) { cmd.Env = []string{} }
