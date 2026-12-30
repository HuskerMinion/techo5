//go:build (dot && !lidar) || panel

package layout

// idmeFallback: the Dot always has /proc/idme, and a panel has no idme at all. The Spot's is in
// spot_mainline.go.
func idmeFallback(string) (string, bool) { return "", false }
