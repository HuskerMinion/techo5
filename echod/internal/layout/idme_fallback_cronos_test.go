//go:build !dot && !spot && !panel

package layout

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// fakeIdme builds a "beefdeed" v2 image with one serial item.
func fakeIdme(name, val string) []byte {
	b := make([]byte, 0x10, 0x100)
	copy(b, "beefdeed")
	copy(b[8:], "2.1")
	binary.LittleEndian.PutUint32(b[0x0c:], 1)
	item := make([]byte, 28)
	copy(item, name)
	binary.LittleEndian.PutUint32(item[16:], uint32(len(val)+1))
	return append(append(b, item...), append([]byte(val), 0)...)
}

func TestIdmeFallbackOnMainlineCronos(t *testing.T) {
	img := filepath.Join(t.TempDir(), "boot1")
	if err := os.WriteFile(img, fakeIdme("serial", "TESTSERIAL0001"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func(p string, a, c bool) { idmeBootArea, athenaMainline, cronosMainline = p, a, c }(idmeBootArea, athenaMainline, cronosMainline)
	idmeBootArea = img
	for _, tc := range []struct {
		name         string
		athena, cron bool
		want         bool
	}{
		{"neither (4.9 or other board)", false, false, false},
		{"athena mainline", true, false, true},
		{"cronos mainline", false, true, true},
	} {
		athenaMainline, cronosMainline = tc.athena, tc.cron
		v, ok := idmeFallback("serial")
		if ok != tc.want || (ok && v != "TESTSERIAL0001") {
			t.Errorf("%s: idmeFallback = %q, %v; want ok=%v", tc.name, v, ok, tc.want)
		}
	}
}
