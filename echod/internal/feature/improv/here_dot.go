//go:build dot

package improv

// Here: the Echo Dot and the Echo 2nd gen have no screen to choose a network on, so Improv is how
// they are given one after the installer.
const Here = true

// OnScreen is false with no screen to start it from.
const OnScreen = false
