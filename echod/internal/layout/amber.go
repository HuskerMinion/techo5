//go:build !dot && !spot && !panel

package layout

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
)

// The Lenovo Smart Display 8 (SD-8501F, Android Things codename "amber") is the ThinkSmart View's
// kin: a Qualcomm APQ8053 with an 800 by 1280 portrait panel (Himax HX83100A, one of the ThinkSmart's
// two) in a 1280 by 800 landscape device, Himax touch, two pairs of digital microphones on the codec's
// one DMIC line, a TI TAS5825M amplifier on the quaternary MI2S, a VCNL4200 light and proximity
// sensor, an OV5693 camera with a slider, and a microphone switch. It runs the ThinkSmart View's
// 64-bit mainline kernel (msm8953-mainline) with a device tree of its own, started by lk2nd from
// system_a, so the board is read from the device tree, as the ThinkSmart's is.
//
// amberCompatible is that tree's root compatible: "lenovo,sd-8501f", "qcom,apq8053", "qcom,msm8953".
// Lenovo's own kernel names only Qualcomm's reference board, and TECHO5 does not run on it.
const amberCompatible = "lenovo,sd-8501f"

// Amber is whether this is the Lenovo Smart Display 8.
func Amber() bool { return Board == boardAmber }

// ThinkSmartKernel is whether the board runs the ThinkSmart View's kernel drivers: the ThinkSmart View
// itself, or the Smart Display 8 (DRM fbdev, gpio-keys, the q6 audio front ends, IIO). It picks
// driver-facing behavior only; what the device is (its name, its MAC, its camera, its updates) stays
// per board.
func ThinkSmartKernel() bool { return Board == boardThinkSmart || Board == boardAmber }

// The Smart Display has no idme. Its MAC is made from the eMMC's CID, as the ThinkSmart View's is
// (with a name of its own in the hash), so a unit keeps one name in Home Assistant whatever its Wi-Fi
// does on a given boot. Without one the API service does not start.
func init() {
	if Board != boardAmber {
		return
	}
	boardIdme = func(name string) (string, bool) {
		if name != "mac_addr" {
			return "", false
		}
		b, err := os.ReadFile(emmcCID)
		if err != nil {
			return "", false
		}
		return amberMAC(string(b))
	}
}

// amberMAC is the address a CID (32 hex digits, as the kernel prints it) gives: the first six bytes of
// a SHA-256 over it, marked locally administered and unicast.
func amberMAC(cid string) (string, bool) {
	cid = strings.ToLower(strings.TrimSpace(cid))
	if len(cid) != 32 || strings.Trim(cid, "0123456789abcdef") != "" {
		return "", false
	}
	h := sha256.Sum256([]byte("techo5-amber-mac:" + cid))
	h[0] = h[0]&0xfc | 0x02
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", h[0], h[1], h[2], h[3], h[4], h[5]), true
}
