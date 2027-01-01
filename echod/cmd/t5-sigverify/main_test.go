package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func hexsum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

type ent struct {
	typ        byte
	name, data string // data is the link target for links
	mode       int64
}

var tree = []ent{
	{tar.TypeDir, "./", "", 0o755},
	{tar.TypeDir, "./bin/", "", 0o755},
	{tar.TypeReg, "./bin/busybox", "bb", 0o4755},
	{tar.TypeLink, "./bin/ls", "./bin/busybox", 0o755},
	{tar.TypeDir, "./sbin/", "", 0o750},
	{tar.TypeSymlink, "./sbin/init", "../bin/busybox", 0o777},
	{tar.TypeDir, "./tmp/", "", 0o1777},
	{tar.TypeReg, "./etc-release", "4.9", 0o444},
}

func tarball(t *testing.T, ents []ent) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, e := range ents {
		h := &tar.Header{Typeflag: e.typ, Name: e.name, Mode: e.mode, ModTime: time.Unix(1700000000, 0)}
		if e.typ == tar.TypeReg {
			h.Size = int64(len(e.data))
		} else {
			h.Linkname = e.data
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			io.WriteString(w, e.data)
		}
	}
	w.Close()
	z.Close()
	return b.Bytes()
}

func wantList() string {
	return hexsum([]byte("bb")) + "  bin/busybox\n" + hexsum([]byte("bb")) + "  bin/ls\n" +
		hexsum([]byte("4.9")) + "  etc-release\nl  sbin/init  ../bin/busybox\n"
}

type rig struct {
	t                                *testing.T
	store                            string
	key                              ed25519.PrivateKey
	tar                              []byte
	manifest, sig, auth, phase, gate string
}

// newRig is a staged return in which everything belongs together. Change a field, then write().
func newRig(t *testing.T, ents []ent) *rig {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	oldKey, oldFloor := releaseKey, floor
	t.Cleanup(func() { releaseKey, floor = oldKey, oldFloor })
	releaseKey, floor = base64.StdEncoding.EncodeToString(pub), "v1.0.113"
	r := &rig{t: t, store: t.TempDir(), key: key, tar: tarball(t, ents)}
	r.sign("v1.0.113", "arm-brownie", "2027-01-01T00:00:00Z", 50000000)
	r.phase = "a-installing id=t1 entry=wireless reuse=replacement\n"
	r.gate = "id=t1\ndirection=return\nstate=active\n"
	return r
}

func (r *rig) sign(version, board, expires string, flash int64) {
	r.manifest = fmt.Sprintf(`{"version":%q,"expires":%q,"rootfs":{%q:{"url":"x","sha256":%q,"size":%d,"tree_flash_bytes":%d}}}`,
		version, expires, board, hexsum(r.tar), len(r.tar), flash)
	r.sig = base64.StdEncoding.EncodeToString(ed25519.Sign(r.key, []byte(r.manifest))) + "\n"
	r.auth = fmt.Sprintf("kind=manifest\nid=t1\nboard=brownie\nmanifest_sha256=%s\ntree_list_sha256=%s\n", hexsum([]byte(r.manifest)), hexsum([]byte(wantList())))
}

func (r *rig) write() {
	r.t.Helper()
	os.MkdirAll(filepath.Join(r.store, "return-49"), 0o755)
	for p, s := range map[string]string{"return-49/manifest.json": r.manifest, "return-49/manifest.json.sig": r.sig,
		"return-49/auth": r.auth, "return-49/phase": r.phase, "migrating-618": r.gate, "return-49/tree.tar": string(r.tar)} {
		if err := os.WriteFile(filepath.Join(r.store, p), []byte(s), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
}

var before = time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

func (r *rig) run(args ...string) (string, error) {
	var out bytes.Buffer
	err := run(args, &out, before)
	return out.String(), err
}

func TestReleaseKeyIsTheUpdaters(t *testing.T) {
	src, err := os.ReadFile("../../internal/update/trust.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "\nvar releaseKey = \""+releaseKey+"\"\n") {
		t.Fatal("releaseKey differs from internal/update's")
	}
	if floor != "" {
		t.Fatal("the oldest release is set by the build, not here")
	}
}

func TestCheckListAndUnpack(t *testing.T) {
	r := newRig(t, tree)
	r.write()
	got, err := r.run("check", r.store)
	want := fmt.Sprintf("version=v1.0.113\ntar_sha256=%s\ntar_size=%d\ntree_flash_bytes=50000000\n", hexsum(r.tar), len(r.tar))
	if err != nil || got != want {
		t.Fatalf("check: %q, %v", got, err)
	}
	if got, err = r.run("list", r.store); err != nil || got != wantList() {
		t.Fatalf("list: %q, %v", got, err)
	}
	dir := t.TempDir()
	if _, err = r.run("unpack", r.store, dir); err != nil {
		t.Fatal(err)
	}
	for p, m := range map[string]os.FileMode{"bin/busybox": 0o755 | os.ModeSetuid, "sbin": 0o750 | os.ModeDir,
		"tmp": 0o777 | os.ModeDir | os.ModeSticky, "etc-release": 0o444} {
		fi, err := os.Lstat(filepath.Join(dir, p))
		if err != nil || fi.Mode() != m || fi.ModTime().Unix() != 1700000000 {
			t.Errorf("%s: %v, %v", p, fi, err)
		}
	}
	a, _ := os.Stat(filepath.Join(dir, "bin/busybox"))
	b, _ := os.Stat(filepath.Join(dir, "bin/ls"))
	if !os.SameFile(a, b) {
		t.Error("the hard link is a copy")
	}
	if l, _ := os.Readlink(filepath.Join(dir, "sbin/init")); l != "../bin/busybox" {
		t.Errorf("symlink: %q", l)
	}
	if _, err = r.run("unpack", r.store, dir); err == nil {
		t.Error("unpacked over a tree")
	}
}

func TestRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(r *rig)
		want   string
	}{
		"manifest changed": {func(r *rig) { r.manifest = strings.Replace(r.manifest, "v1.0.113", "v1.0.114", 1) }, "not signed"},
		"another key": {func(r *rig) {
			_, k, _ := ed25519.GenerateKey(nil)
			r.sig = base64.StdEncoding.EncodeToString(ed25519.Sign(k, []byte(r.manifest)))
		}, "not signed"},
		"no signature":     {func(r *rig) { r.sig = "" }, "malformed"},
		"spliced manifest": {func(r *rig) { a := r.auth; r.sign("v1.0.114", "arm-brownie", "2027-01-01T00:00:00Z", 1); r.auth = a }, "another manifest"},
		"another return":   {func(r *rig) { r.phase = strings.Replace(r.phase, "t1", "t2", 1) }, "not of one return"},
		"another gate":     {func(r *rig) { r.gate = strings.Replace(r.gate, "t1", "t2", 1) }, "not of one return"},
		"a move's gate":    {func(r *rig) { r.gate = strings.Replace(r.gate, "return", "move", 1) }, "not of one return"},
		"no id": {func(r *rig) {
			r.phase, r.gate, r.auth = "armed\n", "direction=return\n", strings.Replace(r.auth, "id=t1\n", "", 1)
		}, "not of one return"},
		"local record":       {func(r *rig) { r.auth = strings.Replace(r.auth, "kind=manifest", "kind=local", 1) }, "not for a downloaded"},
		"another board":      {func(r *rig) { r.sign("v1.0.113", "arm-cannoli", "2027-01-01T00:00:00Z", 1) }, "names no brownie"},
		"no size on flash":   {func(r *rig) { r.sign("v1.0.113", "arm-brownie", "2027-01-01T00:00:00Z", 0) }, "names no brownie"},
		"tar swapped":        {func(r *rig) { r.tar = tarball(r.t, tree[:5]) }, "not the one the release signed"},
		"tar cut":            {func(r *rig) { r.tar = r.tar[:len(r.tar)-9] }, "not the one the release signed"},
		"tar longer":         {func(r *rig) { r.tar = append(r.tar, 0) }, "not the one the release signed"},
		"another list named": {func(r *rig) { r.auth = r.auth[:len(r.auth)-3] + "zz\n" }, "file list"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, tree)
			c.change(r)
			r.write()
			dir := t.TempDir()
			for _, args := range [][]string{{"check", r.store}, {"list", r.store}, {"unpack", r.store, dir}} {
				out, err := r.run(args...)
				if err == nil || !strings.Contains(err.Error(), c.want) || out != "" {
					t.Errorf("%s: %q, %v", args[0], out, err)
				}
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Error("something was unpacked")
			}
		})
	}
}

func TestTheOldestReleaseCountsOnlyForANewReturn(t *testing.T) {
	for _, c := range []struct{ floor, version, want string }{
		{"v1.0.113", "v1.0.112", "older than"}, {"v1.0.113", "v1.0.113-rc1", "older than"}, {"", "v1.0.113", "refuses every one"},
		{"v1.0.113", "v1.0.113", ""}, {"v1.0.113", "v1.1.0", ""},
	} {
		r := newRig(t, tree)
		floor = c.floor
		r.sign(c.version, "arm-brownie", "2027-01-01T00:00:00Z", 1)
		r.write()
		if _, err := r.run("check", "-new", r.store); (c.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c, err)
		}
		for _, args := range [][]string{{"check", r.store}, {"list", r.store}, {"unpack", r.store, t.TempDir()}} {
			if _, err := r.run(args...); err != nil {
				t.Errorf("%+v %s: %v", c, args[0], err)
			}
		}
		if _, err := r.run("ready"); (err == nil) != (c.floor != "") {
			t.Errorf("%+v ready: %v", c, err)
		}
	}
}

func TestExpiryOnlyOnTrustedTimeAndOnlyInCheck(t *testing.T) {
	r := newRig(t, tree)
	r.sign("v1.0.113", "arm-brownie", "2026-12-01T00:00:00Z", 1)
	r.write()
	if _, err := r.run("check", "-new", "-trusted-time", r.store); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("trusted: %v", err)
	}
	for _, args := range [][]string{{"check", r.store}, {"list", r.store}, {"unpack", r.store, t.TempDir()}} {
		if _, err := r.run(args...); err != nil {
			t.Errorf("%s: %v", args[0], err)
		}
	}
	r.sign("v1.0.113", "arm-brownie", "2027-01-01T00:00:00Z", 1)
	r.write()
	if _, err := r.run("check", "-new", "-trusted-time", r.store); err != nil {
		t.Error(err)
	}
}

func TestTarballsNotTaken(t *testing.T) {
	d := func(n string) ent { return ent{tar.TypeDir, n, "", 0o755} }
	f := func(n string) ent { return ent{tar.TypeReg, n, "x", 0o644} }
	for name, ents := range map[string][]ent{
		"up":                 {f("../x")},
		"up inside":          {d("a/"), f("a/../../x")},
		"absolute":           {f("/x")},
		"through a symlink":  {{tar.TypeSymlink, "a", "/etc", 0o777}, f("a/x")},
		"through a file":     {f("a"), f("a/x")},
		"no folder":          {f("a/x")},
		"twice":              {f("a"), f("./a")},
		"symlink then file":  {{tar.TypeSymlink, "a", "b", 0o777}, f("a")},
		"device":             {{tar.TypeChar, "a", "", 0o600}},
		"pipe":               {{tar.TypeFifo, "a", "", 0o600}},
		"hard link up":       {{tar.TypeLink, "a", "../x", 0o600}},
		"hard link later":    {{tar.TypeLink, "a", "b", 0o600}, f("b")},
		"hard link to a dir": {d("b/"), {tar.TypeLink, "a", "b", 0o600}},
		"newline":            {f("a\nb")},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, ents)
			r.write()
			for _, args := range [][]string{{"check", r.store}, {"unpack", r.store, t.TempDir()}} {
				if _, err := r.run(args...); err == nil || !strings.Contains(err.Error(), "staged tarball: ") {
					t.Errorf("%s: %v", args[0], err)
				}
			}
		})
	}
}

// Whatever reads the file after the check reads the copy that was checked.
func TestTheTarballIsReadOnceAndNotAgain(t *testing.T) {
	r := newRig(t, tree)
	r.write()
	p := filepath.Join(r.store, "return-49", "tree.tar")
	entry := binary{SHA256: hexsum(r.tar), Size: int64(len(r.tar))}
	b, err := signedTarball(p, entry)
	if err != nil {
		t.Fatal(err)
	}
	other := tarball(t, append(append([]ent{}, tree...), ent{tar.TypeReg, "./evil", "x", 0o755}))
	if err := os.WriteFile(p, other, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := unpack(b, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "evil")); err == nil {
		t.Error("the changed file was unpacked")
	}
	entry.Size = maxTarball + 1
	if _, err := signedTarball(p, entry); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Error(err)
	}
}

func TestUsage(t *testing.T) {
	for _, a := range [][]string{{}, {"check"}, {"check", "-new"}, {"check", "-trusted-time", "x"}, {"ready", "x"}, {"list", "-trusted-time", "x"}, {"unpack", "x"}, {"run", "x"}, {"check", "a", "b"}} {
		if err := run(a, io.Discard, before); err == nil {
			t.Errorf("%q was taken", a)
		}
	}
}
