//go:build panel

package wake

// ImageDir is empty on the Panel build: the Android app carries its models inside the APK and has no
// boot copy-back directory on disk, so only the marker and listing sides apply.
var ImageDir = ""

// appRestoresStock: the Panel app copies its stock words back at its next start, skipping those with a
// <id>.removed marker.
const appRestoresStock = true
