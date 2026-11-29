//go:build !dot

package portal

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// here is whether the device has the sign-in at all: not on a tablet, whose Wi-Fi is Android's.
func here() bool { return !layout.OnAndroid() }
