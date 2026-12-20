//go:build dot

package timezone

const ServerSettable = true

const ServerWhen = "It is asked from the next restart on."

// restartNTP leaves ntpd running: on the Dot nothing would start it again, so the new server is asked
// from the next start on.
var restartNTP = func() {}

// boardDefaultServers adds nothing on a Dot: its list (etc/techo5/ntp.sh) ends at 1.pool.ntp.org and
// then the gateway, which is not a fixed name the card could show, so the card leaves it out.
var boardDefaultServers = []string{}
