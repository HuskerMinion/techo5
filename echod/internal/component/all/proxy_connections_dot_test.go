//go:build dot && !donut && !lidar

package all

// bluetooth_proxy_connections is put up where the proxy lends connections through bluetoothd
// (feature/bluetooth/central_cannoli.go, central_dot.go): every Dot build but the Echo Dot 3rd
// gen's and the Echo Plus 2nd gen's.
func noProxyConnections() []string { return nil }
