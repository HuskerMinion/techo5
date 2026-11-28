//go:build !dot && !spot && !panel

package screen

import (
	"bytes"
	"testing"
)

// Every checkers panel draws in place but one that flips cleanly; a unit naming no panel draws in
// place too, and a test build that clears the list draws in place on every one.
func TestCheckersPanelsDrawInPlaceButTheCleanOne(t *testing.T) {
	const pre = "console=tty0 lcm=1-st7701s_wsvga_dsi_vdo_checkers_"
	for _, c := range []struct {
		cmdline, clean string
		want           bool
	}{
		{pre + "st_kd_hsd fps=5893", "st_kd_hsd", false},
		{pre + "st_kd_inx fps=5964", "st_kd_hsd", true},
		{pre + "st_kd_inx", "st_kd_hsd", true},
		{pre + "st_inx", "st_kd_hsd", true},
		{"console=tty0", "st_kd_hsd", true},
		{pre + "st_kd_hsd", "", true},
		{pre + "st_kd_hsd", " st_kd_inx , st_kd_hsd ", false},
	} {
		if got := drawsInPlace(c.cmdline, c.clean); got != c.want {
			t.Errorf("drawsInPlace(%q, %q) = %v, want %v", c.cmdline, c.clean, got, c.want)
		}
	}
}

// A board drawing in place keeps the picture the panel was showing: it is copied onto the first page,
// which the panel is panned to once, and from then on a Present writes into that page and pans no
// more.
func TestDrawingInPlaceKeepsThePictureAndStaysOnOnePage(t *testing.T) {
	defer func(v bool) { inPlace = v }(inPlace)
	inPlace = true
	const pageBytes = 16
	d := &Device{pages: 3, page: 2, pageBytes: pageBytes, mem: make([]byte, 3*pageBytes)}
	shown := bytes.Repeat([]byte{7}, pageBytes)
	copy(d.mem[2*pageBytes:], shown)

	d.toOnePage()
	if d.pages != 1 || d.page != 0 {
		t.Fatalf("after toOnePage: %d pages, page %d; want 1 page, page 0", d.pages, d.page)
	}
	if !bytes.Equal(d.mem[:pageBytes], shown) {
		t.Errorf("page 0 holds %v, want what was shown, %v", d.mem[:pageBytes], shown)
	}
	if err := d.pan(0); err != nil || d.page != 0 {
		t.Errorf("pan(0) = %v, page %d; want page 0 and no pan", err, d.page)
	}
}

// A board drawing in place that is already on the first page has nothing to copy or pan.
func TestDrawingInPlaceOnTheFirstPage(t *testing.T) {
	defer func(v bool) { inPlace = v }(inPlace)
	inPlace = true
	d := &Device{pages: 3, page: 0, pageBytes: 4, mem: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}}
	d.toOnePage()
	if d.pages != 1 || d.page != 0 || !bytes.Equal(d.mem[:4], []byte{1, 2, 3, 4}) {
		t.Errorf("after toOnePage: %d pages, page %d, page 0 %v; want 1, 0, [1 2 3 4]", d.pages, d.page, d.mem[:4])
	}
}
