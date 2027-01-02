package config

// Bluetooth is whether the device also acts as a BLE proxy for Home Assistant, and which audio
// device (earbuds, a speaker) it plays to when that device is around.
type Bluetooth struct {
	Proxy bool `json:"proxy"`

	// Audio is the last audio device paired from this device: its address and the name it gave,
	// so the daemon can try it again after a reboot and the screen can say what it is waiting for.
	Audio     string `json:"audio,omitempty"`
	AudioName string `json:"audio_name,omitempty"`

	// SecureConnectionsOff turns the controller's Secure Connections off (btmgmt sc off), for a phone
	// that pairs and is dropped a second or two later with "Authentication Failed" while it is on
	// (#183: a POCO F8 Pro on Android 16). Off is the exception, so the zero value, and a file from
	// before the setting, is on: what every device did until then. This device's own, as the rest
	// of Bluetooth is (KeepOwn): which phones pair with it is a matter of this one's radio.
	SecureConnectionsOff bool `json:"secure_connections_off,omitempty"`

	// ProxyConnections lets Home Assistant connect to BLE devices through the proxy, not only hear them
	// (the Show and the Spot). Off unless asked for: with it on, Home Assistant routes a lock or a
	// sensor through the device whenever it has the best signal, and many BLE devices take one
	// connection only.
	ProxyConnections bool `json:"proxy_connections,omitempty"`

	// Inputs are the Bluetooth game controllers and keyboards explicitly paired on this device,
	// separate from Audio so pairing a controller or keyboard never replaces the remembered speaker or
	// earbuds, and phones paired for audio are never authorized for HID profiles.
	Inputs []BluetoothInput `json:"inputs,omitempty"`
}

// BluetoothInput is a paired Bluetooth controller or keyboard allowed to connect HID profiles.
type BluetoothInput struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

// Off unless asked for: it keeps a radio scanning that shares an antenna with wifi.
const DefaultBluetoothProxy = false

func defaultBluetooth() Bluetooth {
	return Bluetooth{Proxy: DefaultBluetoothProxy}
}

type BluetoothWriter struct{ st *Store }

func (w BluetoothWriter) Proxy(v bool) error {
	return w.st.UpdateChecked(func(c *Config) error { c.Bluetooth.Proxy = v; return nil })
}

// ProxyConnections is whether the proxy lends Home Assistant connections.
func (w BluetoothWriter) ProxyConnections(v bool) error {
	return w.st.UpdateChecked(func(c *Config) error { c.Bluetooth.ProxyConnections = v; return nil })
}

// SecureConnections is the controller's Secure Connections: on, as it comes, or off.
func (w BluetoothWriter) SecureConnections(on bool) error {
	return w.st.Update(func(c *Config) { c.Bluetooth.SecureConnectionsOff = !on })
}

// Audio remembers the audio device; empty forgets it.
func (w BluetoothWriter) Audio(address, name string) error {
	return w.st.Update(func(c *Config) { c.Bluetooth.Audio, c.Bluetooth.AudioName = address, name })
}

// AddInput records or updates an explicitly paired Bluetooth controller or keyboard.
func (w BluetoothWriter) AddInput(address, name, kind string) error {
	if address == "" {
		return nil
	}
	return w.st.Update(func(c *Config) {
		for i := range c.Bluetooth.Inputs {
			if equalFoldAddr(c.Bluetooth.Inputs[i].Address, address) {
				c.Bluetooth.Inputs[i].Address = address
				if name != "" {
					c.Bluetooth.Inputs[i].Name = name
				}
				if kind != "" {
					c.Bluetooth.Inputs[i].Kind = kind
				}
				return
			}
		}
		c.Bluetooth.Inputs = append(c.Bluetooth.Inputs, BluetoothInput{Address: address, Name: name, Kind: kind})
	})
}

// RemoveInput forgets an explicitly paired Bluetooth controller or keyboard by address.
func (w BluetoothWriter) RemoveInput(address string) error {
	return w.st.Update(func(c *Config) {
		kept := c.Bluetooth.Inputs[:0]
		for _, in := range c.Bluetooth.Inputs {
			if !equalFoldAddr(in.Address, address) {
				kept = append(kept, in)
			}
		}
		if len(kept) == 0 {
			c.Bluetooth.Inputs = nil
		} else {
			c.Bluetooth.Inputs = kept
		}
	})
}

func equalFoldAddr(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
