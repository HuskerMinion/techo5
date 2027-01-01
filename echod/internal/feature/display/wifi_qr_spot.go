//go:build spot

package display

// wifiQROffered is false: the Spot's round screen has no QR scan page.
func wifiQROffered() bool { return false }
