//go:build dot && donut

package all

// The Echo Dot 3rd gen's and the Echo Input's proxy makes no connections (feature/bluetooth/central_donut.go).
func noProxyConnections() []string { return []string{"bluetooth_proxy_connections"} }
