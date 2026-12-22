package update

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// A release carries one root filesystem per build, and a build can serve more than one board: the Echo Dot
// 3rd gen's also runs on its 2019 refresh, whose store and boot are its own. A root filesystem from before
// that board was supported has the same key and the same files, so nothing else tells the two apart. On a
// board with a second slot a failed trial goes back to the old one; where the running slot is the one
// replaced (inplace_linux.go) there is no old one. So such a board installs only what says it was made for
// it too.

// boardMarks is the directory of a root filesystem that names those boards, one empty file for each.
const boardMarks = "etc/techo5/boards"

// markedBoard is the mark this device looks for, or "" on the board its build is named after, which every
// root filesystem of that build serves.
var markedBoard string

// errOtherBoard is a release whose root filesystem was not made for this device: fetching it another way
// would not change that.
var errOtherBoard = errors.New("does not support this device")

func otherBoard(version string) error {
	return fmt.Errorf("update: %s %w (%s) yet; nothing was changed", version, errOtherBoard, markedBoard)
}

// indexServes is tarballServes told by a delta's index, before anything else is fetched.
func indexServes(x *delta.Index) error {
	if markedBoard == "" {
		return nil
	}
	if _, ok := x.Lookup(path.Join(boardMarks, markedBoard)); !ok {
		return otherBoard(x.Version)
	}
	return nil
}

// tarballServes says why the downloaded root filesystem at tarball is not one for this device, or nil.
func tarballServes(tarball, version string) error {
	if markedBoard == "" {
		return nil
	}
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("update: reading the root filesystem of %s: %w", version, err)
	}
	mark := path.Join(boardMarks, markedBoard)
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return otherBoard(version)
		}
		if err != nil {
			return fmt.Errorf("update: reading the root filesystem of %s: %w", version, err)
		}
		if path.Clean(h.Name) == mark {
			return nil
		}
	}
}
