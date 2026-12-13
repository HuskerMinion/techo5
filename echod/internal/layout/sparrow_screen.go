//go:build !dot && !spot && !panel

package layout

// The Lenovo Smart Clock (1st gen, Android Things codename "sparrow") on the Show build: a screen device
// with the Show's kind of userland, as the ThinkSmart View is. An MT8167 on Lenovo's own arm64 4.4
// kernel with a 32-bit userland, a 480 by 800 portrait panel (st7701s, DSI video mode) in a landscape
// device, a MediaTek touch controller, two microphones on the AFE's TDM capture and a TAS5805M
// amplifier that user space sets up. Its device tree names only the SoC ("mediatek,mt8167"), which no
// Echo in this build is, so that is the answer.
const sparrowCompatible = "mediatek,mt8167"

// Sparrow is whether this is the Lenovo Smart Clock.
func Sparrow() bool { return Board == boardSparrow }
