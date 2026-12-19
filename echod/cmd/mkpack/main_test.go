package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestNamesFollowTheTarball(t *testing.T) {
	p, i, err := Names("/x/techo5-cannoli-rootfs-v1.0.112.tar.gz")
	if err != nil || p != "techo5-cannoli-files-v1.0.112.pack" || i != "techo5-cannoli-files-v1.0.112.idx.gz" {
		t.Errorf("%s %s %v", p, i, err)
	}
	for _, bad := range []string{"rootfs.tar.gz", "techo5-cannoli-rootfs-v1.tar.xz"} {
		if _, _, err := Names(bad); err == nil {
			t.Errorf("%s named", bad)
		}
	}
}

// What mkpack writes, mkpack -verify passes, twice over the same bytes; a changed pack does not pass.
func TestWriteThenVerify(t *testing.T) {
	dir := t.TempDir()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Name: "./etc/", Typeflag: tar.TypeDir, Mode: 0o755})
	tw.WriteHeader(&tar.Header{Name: "./etc/a", Typeflag: tar.TypeReg, Mode: 0o644, Size: 5})
	tw.Write([]byte("hello"))
	tw.Close()
	zw.Close()
	tb := filepath.Join(dir, "techo5-brownie-rootfs-v1.0.112.tar.gz")
	os.WriteFile(tb, b.Bytes(), 0o644)
	out1, out2 := filepath.Join(dir, "1"), filepath.Join(dir, "2")
	os.Mkdir(out1, 0o755)
	os.Mkdir(out2, 0o755)
	for _, o := range []string{out1, out2} {
		if err := write(tb, o, "v1.0.112", "arm-brownie"); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"techo5-brownie-files-v1.0.112.pack", "techo5-brownie-files-v1.0.112.idx.gz"} {
		a, _ := os.ReadFile(filepath.Join(out1, n))
		c, _ := os.ReadFile(filepath.Join(out2, n))
		if len(a) == 0 || !bytes.Equal(a, c) {
			t.Errorf("%s differs between two runs", n)
		}
	}
	idx, pack := filepath.Join(out1, "techo5-brownie-files-v1.0.112.idx.gz"), filepath.Join(out1, "techo5-brownie-files-v1.0.112.pack")
	if err := check(tb, idx, pack, "v1.0.112", "arm-brownie"); err != nil {
		t.Fatal(err)
	}
	p, _ := os.ReadFile(pack)
	p[0] ^= 1
	os.WriteFile(pack, p, 0o644)
	if err := check(tb, idx, pack, "v1.0.112", "arm-brownie"); err == nil {
		t.Error("a changed pack verified")
	}
	if err := write(tb, out1, "dot-v1.0.112", "arm-brownie"); err == nil {
		t.Error("a tag name was taken as a version")
	}
}
