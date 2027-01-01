//go:build dot || spot || panel

package layout

// AthenaMainline is never true on a Dot, a Spot or a panel.
func AthenaMainline() bool { return false }

// Skylight is never true on a Dot, a Spot or a panel: the Skylight Calendar
// runs the Show build.
func Skylight() bool { return false }

// ThinkSmart is never true on a Dot, a Spot or a panel: the ThinkSmart View runs the Show build.
func ThinkSmart() bool { return false }

// SoundCard: every Dot, Spot and panel plays on card 0.
func SoundCard() string { return "" }

// HasMicrophone: every Dot and Spot has its microphones, and a panel gets
// its microphone from the app.
func HasMicrophone() bool { return true }

// CronosMainline: never here.
func CronosMainline() bool { return false }

// CheckersMainline: never here.
func CheckersMainline() bool { return false }

// CrownMainline: never here.
func CrownMainline() bool { return false }

// ShowMainline: never here.
func ShowMainline() bool { return false }

// ThinkSmartKernel is never true on a Dot, a Spot or a panel.
func ThinkSmartKernel() bool { return false }
