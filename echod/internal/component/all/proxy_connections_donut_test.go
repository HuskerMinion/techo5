//go:build dot && (donut || lidar)

package all

// The Echo Dot 3rd gen's, the Echo Input's and the Echo Plus 2nd gen's proxy makes no connections (feature/bluetooth/central_donut.go).
func noProxyConnections() []string { return []string{"bluetooth_proxy_connections"} }
