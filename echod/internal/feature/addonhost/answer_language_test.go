package addonhost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// A sentence Home Assistant's system language makes nothing of is asked about once more in the screen's.
func TestASentenceIsAskedAboutInTheScreensLanguage(t *testing.T) {
	match := hass.Recognized{Match: true}
	for _, c := range []struct {
		name        string
		language    string
		first       hass.Recognized
		firstErr    error
		secondErr   error
		asked       []string
		match, fail bool
	}{
		{name: "found at once", language: "de", first: match, asked: []string{""}, match: true},
		{name: "found the second time", language: "de", asked: []string{"", "de"}, match: true},
		{name: "no language chosen", asked: []string{""}},
		{name: "a regional form", language: "ca-valencia", asked: []string{"", "ca"}, match: true},
		{name: "the first fails", language: "de", firstErr: errors.New("down"), asked: []string{""}, fail: true},
		{name: "the second fails", language: "de", secondErr: errors.New("down"), asked: []string{"", "de"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked []string
			r, err := recognize(context.Background(), func(_ context.Context, language string) (hass.Recognized, error) {
				asked = append(asked, language)
				if language == "" {
					return c.first, c.firstErr
				}
				if c.secondErr != nil {
					return hass.Recognized{}, c.secondErr
				}
				return match, nil
			}, c.language)
			if !slices.Equal(asked, c.asked) {
				t.Errorf("asked in %q, want %q", asked, c.asked)
			}
			if r.Match != c.match || (err != nil) != c.fail {
				t.Errorf("match %v err %v, want match %v fail %v", r.Match, err, c.match, c.fail)
			}
		})
	}
}
