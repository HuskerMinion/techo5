package delta

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

const h64 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// index writes a header and the entry lines as given (each a JSON object).
func index(lines ...string) []byte {
	head := fmt.Sprintf(`{"format":1,"version":"v1.0.1","board":"arm-cannoli","tarball_sha256":"%s","pack_sha256":"%s","pack_size":1000,"entries":%d}`, h64, h64, len(lines))
	return []byte(head + "\n" + strings.Join(lines, "\n") + "\n")
}

func TestParseTakesAGoodIndex(t *testing.T) {
	x, err := Parse(index(
		`{"path":"etc","type":"d","mode":493}`,
		`{"path":"etc/a","type":"f","mode":420,"size":10,"sha256":"`+h64+`","offset":0,"length":20,"blob":"`+h64+`"}`,
		`{"path":"etc/b","type":"h","link":"etc/a","future_field":1}`,
		`{"path":"etc/c","type":"l","link":"/anywhere/at/all"}`,
		`{"path":"etc/e","type":"f","mode":420,"sha256":"`+EmptySHA256+`"}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(x.Entries) != 5 || len(x.Files()) != 2 {
		t.Fatalf("%d entries", len(x.Entries))
	}
}

func TestParseRefusesWhatCouldEscapeOrOverrun(t *testing.T) {
	file := func(p string, size, off, length int64) string {
		return fmt.Sprintf(`{"path":%q,"type":"f","mode":420,"size":%d,"sha256":"%s","offset":%d,"length":%d,"blob":"%s"}`, p, size, h64, off, length, h64)
	}
	d := `{"path":"etc","type":"d","mode":493}`
	cases := map[string][]byte{
		"absolute":            index(`{"path":"/etc","type":"d","mode":493}`),
		"dot dot":             index(d, `{"path":"etc/../x","type":"d","mode":493}`),
		"dot":                 index(d, `{"path":"etc/./x","type":"d","mode":493}`),
		"empty part":          index(d, `{"path":"etc//x","type":"d","mode":493}`),
		"trailing slash":      index(d, `{"path":"etc/","type":"d","mode":493}`),
		"twice":               index(d, d),
		"out of order":        index(`{"path":"usr","type":"d","mode":493}`, d),
		"no parent":           index(file("etc/a", 1, 0, 10)),
		"parent is a symlink": index(`{"path":"etc","type":"l","link":"/"}`, file("etc/a", 1, 0, 10)),
		"parent is a file":    index(file("etc", 1, 0, 10), file("etc/a", 1, 0, 10)),
		"control character":   index(`{"path":"e\ntc","type":"d","mode":493}`),
		"tmp suffix":          index(d, file("etc/a"+TmpSuffix, 1, 0, 10)),
		"blob past the pack":  index(d, file("etc/a", 1000, 990, 20)),
		"negative offset":     index(d, file("etc/a", 1, -1, 10)),
		"blob too big":        index(d, file("etc/a", 1, 0, 2000)),
		"file too big":        index(d, file("etc/a", MaxFileSize+1, 0, 10)),
		"hard link to a dir":  index(d, `{"path":"etc/b","type":"h","link":"etc"}`),
		"hard link nowhere":   index(d, `{"path":"etc/b","type":"h","link":"etc/zz"}`),
		"hard link escapes":   index(d, `{"path":"etc/b","type":"h","link":"../etc/a"}`),
		"symlink no target":   index(d, `{"path":"etc/b","type":"l"}`),
		"device":              index(d, `{"path":"etc/null","type":"c"}`),
		"mode":                index(`{"path":"etc","type":"d","mode":65535}`),
		"owner":               index(`{"path":"etc","type":"d","mode":493,"uid":-1}`),
		"bad hash":            index(d, `{"path":"etc/a","type":"f","size":1,"sha256":"zz","offset":0,"length":1,"blob":"`+h64+`"}`),
		"empty with a blob":   index(d, `{"path":"etc/a","type":"f","sha256":"`+EmptySHA256+`","offset":0,"length":5,"blob":"`+h64+`"}`),
		"dir with data":       index(`{"path":"etc","type":"d","mode":493,"size":5}`),
		"one blob two ways": index(d, file("etc/a", 10, 0, 10),
			`{"path":"etc/b","type":"f","mode":420,"size":11,"sha256":"`+h64+`","offset":0,"length":10,"blob":"`+h64+`"}`),
		"too many entries": []byte(fmt.Sprintf(`{"format":1,"version":"v","board":"b","tarball_sha256":"%s","pack_sha256":"%s","pack_size":0,"entries":%d}`+"\n", h64, h64, MaxEntries+1)),
		"fewer entries":    bytes.Replace(index(d), []byte(`"entries":1`), []byte(`"entries":2`), 1),
		"more entries":     bytes.Replace(index(d, `{"path":"usr","type":"d","mode":493}`), []byte(`"entries":2`), []byte(`"entries":1`), 1),
		"format":           bytes.Replace(index(d), []byte(`"format":1`), []byte(`"format":2`), 1),
		"no version":       bytes.Replace(index(d), []byte(`"version":"v1.0.1"`), []byte(`"version":""`), 1),
		"long line":        index(`{"path":"etc","type":"d","mode":493,"pad":"` + strings.Repeat("x", maxLine) + `"}`),
		"long path":        index(`{"path":"` + strings.Repeat("x", MaxPath+1) + `","type":"d","mode":493}`),
		"empty":            nil,
		"the sums file":    index(d, file(SumsFile, 1, 0, 10)),
	}
	for name, raw := range cases {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

func TestParseHoldsTheTreeToItsLimit(t *testing.T) {
	lines := []string{`{"path":"d","type":"d","mode":493}`}
	for i := 0; i < 5; i++ {
		lines = append(lines, fmt.Sprintf(`{"path":"d/f%d","type":"f","mode":420,"size":%d,"sha256":"%s","offset":%d,"length":1,"blob":"%s"}`, i, MaxFileSize, h64, i, h64))
	}
	raw := bytes.Replace(index(lines...), []byte(`"pack_size":1000`), []byte(`"pack_size":10`), 1)
	if _, err := Parse(raw); err == nil {
		t.Error("a tree over MaxTreeBytes parsed")
	}
}

func TestParseGzLimits(t *testing.T) {
	if _, err := ParseGz(make([]byte, MaxIndexGz+1)); err == nil {
		t.Error("an index over MaxIndexGz parsed")
	}
	if _, err := ParseGz([]byte("not gzip")); err == nil {
		t.Error("plain bytes parsed")
	}
	bomb := Gzip(bytes.Repeat([]byte{'\n'}, MaxIndexRaw+10))
	if _, err := ParseGz(bomb); err == nil || !strings.Contains(err.Error(), "decompressed") {
		t.Errorf("an index that decompresses past MaxIndexRaw: %v", err)
	}
}

func TestLinkableIsOnlyTheSystemDirectories(t *testing.T) {
	for p, want := range map[string]bool{
		"usr/bin/x": true, "lib/libc.so": true, "bin/busybox": true, "sbin/init": true,
		"etc/passwd": false, "etc/techo5/boot.sh": false, "var/lib/x": false, "usr": false,
		"root/.profile": false, "usrx/a": false,
	} {
		if Linkable(p) != want {
			t.Errorf("Linkable(%q) = %v", p, !want)
		}
	}
}
