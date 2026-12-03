//go:build !panel

package phone

// checkCallSource: an Echo rings for every call the listener is offered. Its firewall already lets in
// only the provider (the registration's connection, and a plain line's door, door.go), and a check here
// would only add ways to miss a call: a name lookup that fails or is slow when the call arrives would
// refuse it.
const checkCallSource = false

// hasFirewall: an Echo's firewall drops what it was not asked for, so a plain line opens a door in it
// for its SIP server's calls (door.go).
const hasFirewall = true
