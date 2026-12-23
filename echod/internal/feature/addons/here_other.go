//go:build !panel

package addons

// Here is true off a Panel: the Linux images run add-ons from userdata (on the Dot, only while it runs
// TECHO5's Linux rather than Fire OS; Run checks).
const Here = true

// wasmHost is false off a Panel: add-ons run as programs of their own, as their own users, and the
// API reaches them over a socket the kernel authenticates (SO_PEERCRED).
const wasmHost = false
