//go:build panel

package wake

// ImageDir is empty on the Panel build: the Android app carries its models inside the APK and has no
// boot copy-back directory on disk, so only the marker and listing sides apply.
var ImageDir = ""
