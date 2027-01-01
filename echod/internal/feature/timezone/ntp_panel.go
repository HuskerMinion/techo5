//go:build panel

package timezone

// Android keeps a tablet's clock: there is no time server to set.
const ServerSettable = false

const ServerWhen = ""

var restartNTP = func() {}

// boardDefaultServers is only here so the package builds: the Panel has no time server card to fill.
var boardDefaultServers = []string{"2.pool.ntp.org"}
