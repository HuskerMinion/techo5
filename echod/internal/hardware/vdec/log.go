//go:build linux

package vdec

import "log/slog"

func warn(msg string, args ...any) { slog.Warn(msg, args...) }
