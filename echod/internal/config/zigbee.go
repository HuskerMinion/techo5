package config

import (
	"errors"
	"net/netip"
	"strings"
)

// Zigbee is the Zigbee and Thread radio of the Echo 4th gen and the Echo Plus 2nd gen, offered to Home Assistant on the network
// (feature/zigbee). Off on a new device: the connection has no login of its own.
type Zigbee struct {
	On bool `json:"on,omitempty"`

	// Thread has a radio that runs one protocol at a time run Thread; Zigbee when not set.
	Thread bool `json:"thread,omitempty"`

	// Address is one more address that may use the radio, besides Home Assistant's own; empty for none.
	Address string `json:"address,omitempty"`
}

// Allowed is Address parsed, the zero Addr for none.
func (z Zigbee) Allowed() netip.Addr {
	a, _ := ParseZigbeeAddress(z.Address)
	return a
}

var errZigbeeAddress = errors.New("that is not one device's IP address")

// ParseZigbeeAddress reads an address somebody typed: one device's, by number. Not a name, which whoever
// answers for it on the network could point anywhere. Empty is none.
func ParseZigbeeAddress(s string) (netip.Addr, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, errZigbeeAddress
	}
	a = a.Unmap().WithZone("")
	if a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return netip.Addr{}, errZigbeeAddress
	}
	return a, nil
}

type ZigbeeWriter struct{ st *Store }

// Clear is the radio as on a new device: off, and nobody's address let in.
func (w ZigbeeWriter) Clear() error {
	return w.st.Update(func(c *Config) { c.Zigbee = Zigbee{} })
}

func (w ZigbeeWriter) On(v bool) error {
	return w.st.Update(func(c *Config) { c.Zigbee.On = v })
}

// Thread chooses the protocol of a radio that runs one at a time.
func (w ZigbeeWriter) Thread(v bool) error {
	return w.st.Update(func(c *Config) { c.Zigbee.Thread = v })
}

// Address saves the one more address, or none; one ParseZigbeeAddress refuses is not stored.
func (w ZigbeeWriter) Address(v string) error {
	a, err := ParseZigbeeAddress(v)
	if err != nil {
		return err
	}
	s := ""
	if a.IsValid() {
		s = a.String()
	}
	return w.st.Update(func(c *Config) { c.Zigbee.Address = s })
}
