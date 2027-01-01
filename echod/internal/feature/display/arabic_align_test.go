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
	// A wrapped LTR continuation line inside an RTL paragraph stays aligned to the right margin.
	para := "درجة الحرارة في الغرفة على Home Assistant."
	cont := "Home Assistant."
	if !isRTLText(para) {
		t.Fatal("expected Arabic paragraph to be RTL")
	}
	wantCont := r.w - r.margin - r.width(f, cont)
	if got := r.lineStartXDir(f, cont, isRTLText(para)); got != wantCont {
		t.Errorf("wrapped RTL continuation alignment: got %d, want %d", got, wantCont)
	}
}
