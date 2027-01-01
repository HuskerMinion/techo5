//go:build !dot && !spot

package display

import (
	"image"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// An add-on's skin chosen while it has no pack wears no skin, so the drawn dashboard keeps the
// house's theme.
func TestAddonSkinWithoutItsPackKeepsTheTheme(t *testing.T) {
	h, _ := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.mu.Unlock()
	refreshAddonSkins()
	_ = config.Set().Screen().Skin("addon:fieldkit")
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	house := dashboard.Theme{Set: true, Background: rgb(0x123456), Card: rgb(0x234567), Text: rgb(0xffffff),
		Sub: rgb(0xcccccc), Accent: rgb(0xff8800), Active: rgb(0xffcc00), Radius: 12}
	if got := r.palette(house); got.bg != house.Background || got.accent != house.Accent {
		t.Errorf("with no pack the dashboard's colors are %+v, not the house's", got)
	}
	h.mu.Lock()
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 1}
	h.mu.Unlock()
	refreshAddonSkins()
	if got := r.palette(house); got.bg == house.Background {
		t.Error("with its pack the add-on's skin did not color the dashboard")
	}
}
