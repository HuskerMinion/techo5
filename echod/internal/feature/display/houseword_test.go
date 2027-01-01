//go:build !dot

package display

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/houseword"
	"github.com/HuskerMinion/techo5/echod/internal/feature/takes"
)

// An offer of the house word is a page of its own: a tap on another asking's page, or on the last
// offer's, does not answer it.
func TestAnOfferIsItsOwnPage(t *testing.T) {
	j := houseword.Ask{ID: "abc", From: "Kitchen", Code: "042 917"}
	if got := pageKey(takes.Card{}, j); got != joinKey(j) || got == 0 {
		t.Fatalf("the page drawn is %x, not the offer's", got)
	}
	if joinKey(j) == letInKey("abc") || joinKey(j) == joinKey(houseword.Ask{ID: "abd"}) {
		t.Fatal("the offer's page is another's")
	}
	if pageKey(takes.Card{}, houseword.Ask{}) != 0 {
		t.Fatal("a page with nothing asked")
	}
}
