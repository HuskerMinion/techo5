//go:build !dot

package wifiwatch

// watchBroadcasts is off away from the Dots (broadcast_dot.go).
const watchBroadcasts = false

// refreshAfterReassociate is off away from the Dots (rejoin.go).
const refreshAfterReassociate = false

// bringBack is off away from the Dots, whose boot scripts have a network keeper (offline.go).
const bringBack = false
