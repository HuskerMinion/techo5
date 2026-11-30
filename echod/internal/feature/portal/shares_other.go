//go:build !spot || dot

package portal

// sharesLinkChannel is whether the radio keeps an access point on the Wi-Fi link's channel whatever iw
// says (here_spot.go); elsewhere iw's "#channels <= 1" tells it (radioOf).
const sharesLinkChannel = false
