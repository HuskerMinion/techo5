//go:build !dot

package display

import "github.com/HuskerMinion/techo5/echod/pkg/addonapi"

// answerPage is a page with something to tap and no picture: a picture is decoded in the background,
// and would differ between two frames compared pixel by pixel.
func answerPage() addonapi.Block {
	return addonapi.Column(
		addonapi.Row(addonapi.Chip("shopping", "Shopping", "mdi:cart")),
		addonapi.Block{Type: addonapi.BlockText, ID: "step", Text: "Lights on"},
	)
}
