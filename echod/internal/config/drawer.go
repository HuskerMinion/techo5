package config

import (
	"fmt"
	"slices"
)

// Drawer keys are stable names for the tabs, rather than their position or translated label.
const (
	DrawerCameras  = "cameras"
	DrawerRadio    = "radio"
	DrawerAnnounce = "announce"
	DrawerCall     = "call"
	DrawerTodo     = "todo"
	DrawerAddons   = "addons"
)

// DrawerKeys is the default order, including tabs that are only available on some devices or
// after their corresponding feature has been configured.
func DrawerKeys() []string {
	return []string{DrawerCameras, DrawerRadio, DrawerAnnounce, DrawerCall, DrawerTodo, DrawerAddons}
}

// VisibleDrawerTabs keeps the owner's order among the currently available tabs and skips excluded
// ones. Newly added tabs appear at the end. If all the chosen tabs have become unavailable, keep
// Radio accessible instead of giving the drawer an empty tab bar.
func (s Screen) VisibleDrawerTabs(available []string) []string {
	var visible []string
	for _, key := range s.DrawerOrder {
		if slices.Contains(available, key) && !slices.Contains(s.DrawerExclude, key) && !slices.Contains(visible, key) {
			visible = append(visible, key)
		}
	}
	for _, key := range available {
		if !slices.Contains(s.DrawerExclude, key) && !slices.Contains(visible, key) {
			visible = append(visible, key)
		}
	}
	if len(visible) == 0 && len(available) > 0 {
		if slices.Contains(available, DrawerRadio) {
			return []string{DrawerRadio}
		}
		return []string{available[0]}
	}
	return visible
}

// DrawerTabs saves both choices together. Empty slices leave every tab in its original order, and
// are omitted from the settings file. The drawer is a navigation preference, not access control.
func (w ScreenWriter) DrawerTabs(order, exclude []string) error {
	keys := DrawerKeys()
	for _, list := range [][]string{order, exclude} {
		seen := make(map[string]bool, len(list))
		for _, key := range list {
			if !slices.Contains(keys, key) || seen[key] {
				return fmt.Errorf("drawer: invalid or repeated tab %q", key)
			}
			seen[key] = true
		}
	}
	if len(exclude) == len(keys) {
		return fmt.Errorf("drawer: at least one tab is required")
	}
	var o, x []string
	if len(order) > 0 && !slices.Equal(order, keys) {
		o = slices.Clone(order)
	}
	if len(exclude) > 0 {
		x = slices.Clone(exclude)
	}
	return w.st.Update(func(c *Config) {
		c.Screen.DrawerOrder, c.Screen.DrawerExclude = o, x
	})
}
