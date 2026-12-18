package extract

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// StagedSource is the source as a staged copy's own build.prop names it: the device, build and display
// ID read on this device from what it received, not from what the sender said. A copy of Amazon's engine
// read on the owner's computer is checked with it (owner, 2026-12-18; [review]: the board must not rest on
// the browser's word), exactly as a file read here is checked with the build.prop it holds.
func StagedSource(stageDir string) (SourceInfo, error) {
	p := filepath.Join(stageDir, "build.prop")
	f, err := os.OpenFile(p, os.O_RDONLY|oNoFollow, 0)
	if err != nil {
		return SourceInfo{}, fmt.Errorf("%w: the copy holds no build.prop", ErrFormat)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return SourceInfo{}, fmt.Errorf("%w: build.prop is not a regular file", ErrFormat)
	}
	data, err := readBoundedPropBytes(f, "build.prop")
	if err != nil {
		return SourceInfo{}, err
	}
	var info SourceInfo
	applyBuildProps(parsePropBytes(bytes.Clone(data)), &info, true)
	if strings.TrimSpace(info.Device) == "" {
		return SourceInfo{}, fmt.Errorf("%w: the copy's build.prop names no device", ErrFormat)
	}
	return info, nil
}

// CheckStagedBoard checks a staged copy of Amazon's engine for this board on its own build.prop, with
// what the extractor said of the file (claimed: its kind, device, update target, incremental) held to it:
// the kind must be one this reader knows and not an incremental update, the device must be the
// build.prop's, and the board check is CheckBoard's on the build.prop's device with the claimed kind and
// update target (so an update file must name a target device, matched by the board's names). Both the
// device's own extractor and the reader on the owner's computer are checked with it ([review] on
// feat-xword: neither proves a crafted file, so neither is trusted past what arrived).
func CheckStagedBoard(stageDir string, claimed SourceInfo, board string) (SourceInfo, error) {
	if claimed.Incremental {
		return SourceInfo{}, ErrIncremental
	}
	if !knownSourceKind(claimed.Kind) {
		return SourceInfo{}, fmt.Errorf("%w: unknown source kind %s", ErrFormat, safeDisplayValue(string(claimed.Kind)))
	}
	info, err := StagedSource(stageDir)
	if err != nil {
		return SourceInfo{}, err
	}
	if dev := strings.TrimSpace(claimed.Device); dev != strings.TrimSpace(info.Device) {
		return SourceInfo{}, &BoardMismatchError{Got: safeDisplayValue(dev), Want: board}
	}
	info.Kind, info.OTADevice = claimed.Kind, strings.TrimSpace(claimed.OTADevice)
	if err := CheckBoard(info, board); err != nil {
		return SourceInfo{}, err
	}
	return info, nil
}

func knownSourceKind(k SourceKind) bool {
	switch k {
	case SourceRawExt4, SourceRawSquashFS, SourceSparseExt4, SourceSparseSquash, SourcePayload,
		SourcePayloadZip, SourceBlockOTA, SourceFileZip, SourceTWRPTar:
		return true
	}
	return false
}
