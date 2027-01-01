package fonts

import (
	"strings"
	"testing"

	"golang.org/x/text/unicode/bidi"
)

func TestArabicDirectionalRuns(t *testing.T) {
	for _, digits := range []string{"123", "\u0661\u0662\u0663", "\u06f1\u06f2\u06f3"} {
		text := "\u0645\u0631\u062d\u0628\u0627 " + digits
		rr, ok := visualDirectionalRuns(text)
		if !ok || len(rr) != 2 {
			t.Fatalf("unexpected runs for %q: %v", text, rr)
		}
		if strings.TrimSpace(rr[0].String()) != digits || rr[0].Direction() != bidi.LeftToRight {
			t.Errorf("incorrect digit run: %q", rr[0].String())
		}
		if strings.TrimSpace(rr[1].String()) != "\u0645\u0631\u062d\u0628\u0627" || rr[1].Direction() != bidi.RightToLeft {
			t.Errorf("incorrect Arabic run: %q", rr[1].String())
		}
	}
}
