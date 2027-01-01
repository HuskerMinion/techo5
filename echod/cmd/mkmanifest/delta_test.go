package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/update"
	"github.com/HuskerMinion/techo5/echod/internal/update/delta"
)

// deltaRelease writes a rootfs tarball and the pack and index mkpack would write for it.
func deltaRelease(t *testing.T, dir, version string) (tarball, index, pack string) {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Name: "./usr/", Typeflag: tar.TypeDir, Mode: 0o755})
	body := []byte("echod " + version)
	tw.WriteHeader(&tar.Header{Name: "./usr/echod", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))})
	tw.Write(body)
	tw.Close()
	zw.Close()
	tarball = filepath.Join(dir, "techo5-cannoli-rootfs-"+version+".tar.gz")
	os.WriteFile(tarball, b.Bytes(), 0o644)
	var p bytes.Buffer
	made, err := delta.Make(bytes.NewReader(b.Bytes()), version, "arm-cannoli", &p)
	if err != nil {
		t.Fatal(err)
	}
	index = filepath.Join(dir, "techo5-cannoli-files-"+version+".idx.gz")
	pack = filepath.Join(dir, "techo5-cannoli-files-"+version+".pack")
	os.WriteFile(index, delta.Gzip(made.Raw), 0o644)
	os.WriteFile(pack, p.Bytes(), 0o644)
	return
}

func TestDeltaIsSignedOnlyWhenItIsTheTarballs(t *testing.T) {
	dir := t.TempDir()
	echod := filepath.Join(dir, "echod-arm-cannoli")
	os.WriteFile(echod, []byte("binary"), 0o755)
	tb, idx, pack := deltaRelease(t, dir, "v1.0.112")
	out := filepath.Join(dir, "manifest.json")
	builds := map[string]string{"arm-cannoli": echod}
	rootfs := map[string]string{"arm-cannoli": tb}
	m := update.Manifest{Version: "v1.0.112", Expires: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)}

	if err := runDelta(m, "https://example/dl", builds, rootfs, deltaFiles{"arm-cannoli": {idx, pack}}, nil, out); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	var got update.Manifest
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	d := got.Rootfs["arm-cannoli"].Delta
	if d == nil || d.Index.URL != "https://example/dl/"+filepath.Base(idx) || d.Pack.URL != "https://example/dl/"+filepath.Base(pack) || d.Pack.Size <= 0 {
		t.Fatalf("delta %+v", d)
	}
	if !got.Expires.Equal(m.Expires) {
		t.Errorf("expires %v", got.Expires)
	}

	// A pack changed after mkpack wrote it, an index of another release, a delta for a rootfs not given.
	p, _ := os.ReadFile(pack)
	p[len(p)-1] ^= 1
	bad := filepath.Join(dir, "bad.pack")
	os.WriteFile(bad, p, 0o644)
	_, idx2, pack2 := deltaRelease(t, t.TempDir(), "v1.0.111")
	for name, ds := range map[string]deltaFiles{
		"changed pack":  {"arm-cannoli": {idx, bad}},
		"other release": {"arm-cannoli": {idx2, pack2}},
		"no rootfs":     {"arm-brownie": {idx, pack}},
	} {
		os.Remove(out)
		if err := runDelta(m, "https://example/dl", builds, rootfs, ds, nil, out); err == nil {
			t.Errorf("%s: signed", name)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("%s: wrote a manifest", name)
		}
	}
}

func TestDeltaFlagNeedsAKeyAndTwoFiles(t *testing.T) {
	d := deltaFiles{}
	for _, v := range []string{"arm-cannoli=a.idx.gz", "=a,b", "arm cannoli=a,b", "arm-cannoli=,b"} {
		if err := d.Set(v); err == nil {
			t.Errorf("%q taken", v)
		}
	}
	if err := d.Set("arm-cannoli=a.idx.gz,b.pack"); err != nil {
		t.Fatal(err)
	}
	if err := d.Set("arm-cannoli=c,d"); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a key twice: %v", err)
	}
}
