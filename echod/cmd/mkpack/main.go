// Command mkpack writes a release's delta files for one board from its rootfs tarball: the pack (every
// regular file compressed alone with zstd) and its index, as internal/update/delta describes them. A
// unit with the delta client then downloads only the files it does not already have.
//
//	mkpack -board arm-cannoli -version v1.0.112 -rootfs techo5-cannoli-rootfs-v1.0.112.tar.gz -out-dir out
//
// writes out/techo5-cannoli-files-v1.0.112.pack and .idx.gz, named after the tarball. The same tarball
// always gives the same two files, so mkmanifest -delta can make them again and refuse to sign a pair
// that differs. -verify rebuilds the tree from an index and a pack and compares it with the tarball's.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

func main() {
	var (
		board   = flag.String("board", "", "the board key the rootfs is published under (arm-cannoli, arm-brownie)")
		version = flag.String("version", "", "the release version, as the manifest names it")
		rootfs  = flag.String("rootfs", "", "the rootfs tarball (.tar.gz)")
		outDir  = flag.String("out-dir", "", "where the pack and the index are written (default: beside the tarball)")
		verify  = flag.Bool("verify", false, "check -index and -pack against -rootfs instead of writing them")
		index   = flag.String("index", "", "with -verify: the index (.idx.gz)")
		pack    = flag.String("pack", "", "with -verify: the pack")
	)
	flag.Parse()
	var err error
	if *verify {
		err = check(*rootfs, *index, *pack, *version, *board)
	} else {
		err = write(*rootfs, *outDir, *version, *board)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Names are the pack and index file names for a rootfs tarball's name:
// techo5-cannoli-rootfs-v1.0.112.tar.gz gives techo5-cannoli-files-v1.0.112.pack and .idx.gz.
func Names(tarball string) (pack, index string, err error) {
	base := filepath.Base(tarball)
	stem, ok := strings.CutSuffix(base, ".tar.gz")
	if !ok || !strings.Contains(stem, "-rootfs-") {
		return "", "", fmt.Errorf("mkpack: %s is not named <name>-rootfs-<version>.tar.gz", base)
	}
	stem = strings.Replace(stem, "-rootfs-", "-files-", 1)
	return stem + ".pack", stem + ".idx.gz", nil
}

func args(rootfs, version, board string) error {
	if rootfs == "" || version == "" || board == "" {
		return fmt.Errorf("mkpack: -rootfs, -version and -board are required")
	}
	if strings.ContainsAny(board, " \t/") {
		return fmt.Errorf("mkpack: %q is not a board key", board)
	}
	return update.ValidVersion(version)
}

func write(rootfs, outDir, version, board string) error {
	if err := args(rootfs, version, board); err != nil {
		return err
	}
	packName, indexName, err := Names(rootfs)
	if err != nil {
		return err
	}
	if outDir == "" {
		outDir = filepath.Dir(rootfs)
	}
	t, err := os.Open(rootfs)
	if err != nil {
		return err
	}
	defer t.Close()
	packPath, indexPath := filepath.Join(outDir, packName), filepath.Join(outDir, indexName)
	p, err := os.Create(packPath + ".tmp")
	if err != nil {
		return err
	}
	made, err := delta.Make(t, version, board, p)
	if cerr := p.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(packPath + ".tmp")
		return err
	}
	if err := os.WriteFile(indexPath, delta.Gzip(made.Raw), 0o644); err != nil {
		return err
	}
	if err := os.Rename(packPath+".tmp", packPath); err != nil {
		return err
	}
	var files, bytes int64
	for _, e := range made.Index.Files() {
		files++
		bytes += e.Size
	}
	fmt.Printf("mkpack: %s: %d entries, %d regular files (%d bytes); pack %d bytes, sha256 %s; index %s\n",
		board, len(made.Index.Entries), files, bytes, made.PackSize, made.PackSHA256, indexPath)
	return nil
}

func check(rootfs, index, pack, version, board string) error {
	if err := args(rootfs, version, board); err != nil {
		return err
	}
	if index == "" || pack == "" {
		return fmt.Errorf("mkpack: -verify needs -index and -pack")
	}
	x, err := delta.CheckRelease(rootfs, index, pack, version, board)
	if err != nil {
		return err
	}
	fmt.Printf("mkpack: %s and %s rebuild the %d entries of %s\n", filepath.Base(index), filepath.Base(pack), len(x.Entries), filepath.Base(rootfs))
	return nil
}
