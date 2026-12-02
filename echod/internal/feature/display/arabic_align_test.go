//go:build !dot && !spot

package display

import (
	"testing"

	"golang.org/x/image/font/basicfont"
)

func TestArabicLineAlignment(t *testing.T) {
	r := testRenderer()
	f := basicfont.Face7x13
	cases := []struct {
		text string
		rtl  bool
	}{
		{"مرحبا بكم", true},
		{"١٢٣ درجة الحرارة", true},
		{"(مرحبا بكم)", true},
		{"مرحبا Home Assistant", true},
		{"Home Assistant مرحبا", false},
		{"Hello World", false},
		{"שלום", true},
		{"12345", false},
		{"", false},
	}
	for _, tc := range cases {
		want := r.margin
		if tc.rtl {
			want = r.w - r.margin - r.width(f, tc.text)
		}
		if got := r.lineStartX(f, tc.text); got != want {
			t.Errorf("alignment for %q: got %d, want %d", tc.text, got, want)
		}
	}
}
