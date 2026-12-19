package delta

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// CheckRelease proves a published index and pack against the tarball they were made from: the index is
// made again from the tarball and has to be the same bytes, the pack has to be the bytes the index
// names, and every blob has to decompress to the file the index says. version and board are what the
// index must name. The release tooling runs it before signing (mkmanifest -delta) and after publishing
// (mkpack -verify), so a pack or index changed after mkpack wrote it cannot be signed or go unnoticed.
func CheckRelease(tarball, indexGz, pack, version, board string) (*Index, error) {
	gz, err := os.ReadFile(indexGz)
	if err != nil {
		return nil, err
	}
	x, err := ParseGz(gz)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", indexGz, err)
	}
	if x.Version != version || x.Board != board {
		return nil, fmt.Errorf("delta: %s is for %s %s, not %s %s", indexGz, x.Board, x.Version, board, version)
	}
	raw, _ := Gunzip(gz)
	t, err := os.Open(tarball)
	if err != nil {
		return nil, err
	}
	defer t.Close()
	made, err := Make(t, version, board, io.Discard)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(made.Raw, raw) {
		return nil, fmt.Errorf("delta: %s is not the index %s gives; make it again with mkpack", indexGz, tarball)
	}
	p, err := os.Open(pack)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	h := sha256.New()
	n, err := io.Copy(h, p)
	if err != nil {
		return nil, err
	}
	if n != x.PackSize || hex.EncodeToString(h.Sum(nil)) != x.PackSHA256 {
		return nil, fmt.Errorf("delta: %s is not the pack its index names (%d bytes, sha256 %s)", pack, x.PackSize, x.PackSHA256)
	}
	if err := CheckPack(x, p); err != nil {
		return nil, err
	}
	return x, nil
}
