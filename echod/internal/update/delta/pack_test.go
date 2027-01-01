package delta

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// member is one entry of a test tarball.
type member struct {
	name, body, link string
	typ              byte
	mode             int64
}

// tarball is a gzip tarball of the members, in the order given, as the release build writes one: "./"
// in front of every name, directories with a "/" behind.
func tarball(t testing.TB, ms []member) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, m := range ms {
		h := &tar.Header{Name: "./" + m.name, Typeflag: m.typ, Mode: m.mode, Linkname: m.link, Uid: os.Getuid(), Gid: os.Getgid()}
		if m.typ == tar.TypeDir {
			h.Name += "/"
		}
		if m.typ == tar.TypeReg {
			h.Size = int64(len(m.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if m.typ == tar.TypeReg {
			tw.Write([]byte(m.body))
		}
	}
	tw.Close()
	zw.Close()
	return b.Bytes()
}

func dir(name string) member { return member{name: name, typ: tar.TypeDir, mode: 0o755} }
func file(name, body string, mode int64) member {
	return member{name: name, body: body, typ: tar.TypeReg, mode: mode}
}

// rootfs is a small tree with every kind of entry a slot holds.
func rootfs(echod string) []member {
	big := strings.Repeat("library bytes that do not change between releases ", 4000)
	return []member{
		{name: "", typ: tar.TypeDir, mode: 0o755},
		dir("bin"), dir("etc"), dir("etc/techo5"), dir("sbin"), dir("usr"), dir("usr/lib"), dir("usr/local"),
		dir("usr/local/bin"), dir("tmp"),
		file("bin/busybox.static", "busybox", 0o755),
		{name: "bin/busybox", link: "bin/busybox.static", typ: tar.TypeLink},
		{name: "bin/sh", link: "busybox", typ: tar.TypeSymlink, mode: 0o777},
		{name: "sbin/init", link: "/bin/busybox", typ: tar.TypeSymlink, mode: 0o777},
		file("etc/inittab", "::sysinit:/etc/techo5/boot.sh\n", 0o644),
		file("etc/passwd", "root:x:0:0::/root:/bin/sh\n", 0o644),
		file("etc/techo5/boot.sh", "#!/bin/sh\n", 0o755),
		file("etc/techo5-release", "techo5 rootfs "+echod+"\n", 0o644),
		file("etc/empty", "", 0o600),
		file("usr/lib/libbig.so", big, 0o755),
		file("usr/lib/libsame.so", big, 0o755), // the same content under a second name
		file("usr/lib/setuid", "suid", 0o4755),
		file("usr/local/bin/echod", "echod "+echod, 0o755),
		{name: "usr/local/bin/btbridge", link: "usr/local/bin/echod", typ: tar.TypeLink},
	}
}

func makeAll(t testing.TB, tb []byte, version string) (*Made, []byte) {
	t.Helper()
	var pack bytes.Buffer
	m, err := Make(bytes.NewReader(tb), version, "arm-cannoli", &pack)
	if err != nil {
		t.Fatal(err)
	}
	return m, pack.Bytes()
}

func TestMakeIsDeterministicAndChecks(t *testing.T) {
	tb := tarball(t, rootfs("v1.0.2"))
	a, packA := makeAll(t, tb, "v1.0.2")
	b, packB := makeAll(t, tb, "v1.0.2")
	if !bytes.Equal(a.Raw, b.Raw) || !bytes.Equal(packA, packB) || !bytes.Equal(Gzip(a.Raw), Gzip(b.Raw)) {
		t.Fatal("the same tarball made two different packs or indexes")
	}
	x, err := Parse(a.Raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckPack(x, bytes.NewReader(packA)); err != nil {
		t.Fatal(err)
	}
	// One blob for the two files with the same content, and the empty file has none.
	big, _ := x.Lookup("usr/lib/libbig.so")
	same, _ := x.Lookup("usr/lib/libsame.so")
	if big.Offset != same.Offset || big.Blob != same.Blob {
		t.Errorf("files with the same content got two blobs")
	}
	if e, _ := x.Lookup("etc/empty"); e.Length != 0 || e.SHA256 != EmptySHA256 {
		t.Errorf("empty file: %+v", e)
	}
	// The files that change every release are last in the pack.
	echod, _ := x.Lookup("usr/local/bin/echod")
	for _, e := range x.Files() {
		if e.Size > 0 && !Frequent(e.Path) && e.Offset > echod.Offset {
			t.Errorf("%s is after echod in the pack", e.Path)
		}
	}
	if e, _ := x.Lookup("usr/local/bin/btbridge"); e.Type != TypeHardlink || e.Link != "usr/local/bin/echod" {
		t.Errorf("btbridge: %+v", e)
	}
	if e, _ := x.Lookup("usr/lib/setuid"); e.Mode != 0o4755 {
		t.Errorf("setuid mode %o", e.Mode)
	}
	// A pack with a changed byte is refused.
	bad := bytes.Clone(packA)
	bad[len(bad)-3] ^= 1
	if err := CheckPack(x, bytes.NewReader(bad)); err == nil {
		t.Error("a changed pack passed")
	}
}

func TestCheckReleaseRefusesAnythingButWhatMkpackMade(t *testing.T) {
	d := t.TempDir()
	tb := tarball(t, rootfs("v1.0.2"))
	m, pack := makeAll(t, tb, "v1.0.2")
	write := func(name string, b []byte) string {
		p := filepath.Join(d, name)
		os.WriteFile(p, b, 0o644)
		return p
	}
	tp, ip, pp := write("t.tar.gz", tb), write("i.idx.gz", Gzip(m.Raw)), write("p.pack", pack)
	if _, err := CheckRelease(tp, ip, pp, "v1.0.2", "arm-cannoli"); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckRelease(tp, ip, pp, "v1.0.3", "arm-cannoli"); err == nil {
		t.Error("an index for another version passed")
	}
	if _, err := CheckRelease(tp, ip, pp, "v1.0.2", "arm-brownie"); err == nil {
		t.Error("an index for another board passed")
	}
	// An index edited after mkpack (a mode changed) parses, but is not the one the tarball gives.
	edited := bytes.Replace(m.Raw, []byte(`"mode":2541`), []byte(`"mode":493`), 1)
	if bytes.Equal(edited, m.Raw) {
		t.Fatal("test index has no setuid entry to edit")
	}
	if _, err := CheckRelease(tp, write("e.idx.gz", Gzip(edited)), pp, "v1.0.2", "arm-cannoli"); err == nil {
		t.Error("an edited index passed")
	}
	bad := bytes.Clone(pack)
	bad[0] ^= 1
	if _, err := CheckRelease(tp, ip, write("b.pack", bad), "v1.0.2", "arm-cannoli"); err == nil {
		t.Error("an edited pack passed")
	}
	other, _ := makeAll(t, tarball(t, rootfs("v1.0.1")), "v1.0.2")
	if _, err := CheckRelease(tp, write("o.idx.gz", Gzip(other.Raw)), pp, "v1.0.2", "arm-cannoli"); err == nil {
		t.Error("an index of another tarball passed")
	}
}

func TestMakeRefusesWhatASlotNeverHolds(t *testing.T) {
	for name, ms := range map[string][]member{
		"device node": {dir("dev"), {name: "dev/null", typ: tar.TypeChar}},
		"twice":       {dir("etc"), file("etc/a", "1", 0o644), file("etc/a", "2", 0o644)},
		"escape":      {file("../x", "1", 0o644)},
		"no parent":   {file("etc/a", "1", 0o644)},
	} {
		var pack bytes.Buffer
		if _, err := Make(bytes.NewReader(tarball(t, ms)), "v1.0.0", "arm-cannoli", &pack); err == nil {
			t.Errorf("%s: made a pack", name)
		}
	}
}

func TestTheWindowIsHeldTo8MiB(t *testing.T) {
	big := bytes.Repeat([]byte("0123456789abcdef"), (12<<20)/16)
	for i := range big {
		big[i] ^= byte(i * 7 >> 3)
	}
	z, err := Compress(big)
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDecoder(bytes.NewReader(z))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var out bytes.Buffer
	if _, err := out.ReadFrom(d); err != nil {
		t.Fatalf("a file larger than the window did not decode within it: %v", err)
	}
	if !bytes.Equal(out.Bytes(), big) {
		t.Fatal("round trip changed the file")
	}
}
