//go:build spot

package display

// signInUp is whether a sign-in page is up: never on the Spot, which says the network wants a sign-in
// over its clock (linkWord) and has no hotspot to offer.
func signInUp() bool { return false }
