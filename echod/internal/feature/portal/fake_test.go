package portal

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The tests are of a device that may open the hotspot, whatever the build: a Dot build's is the Dot 3's
// board (here_dot.go), which the machine running them is not.
func init() { hotspotHere = func() bool { return true } }

// fakeHost is a device for the tests: it records every command and process, keeps its files in memory,
// and fails a command, or brings hostapd up or not, as a test says.
type fakeHost struct {
	mu             sync.Mutex
	cmds           [][]string
	files          map[string][]byte
	modes          map[string]os.FileMode
	procs          map[string]*fakeProc
	held           bool
	ended          []string
	noAP           bool   // ap0 is not there
	iwList         string // what `iw list` says
	silent         bool   // hostapd never says AP-ENABLED
	failCmd        string // a command line containing this fails
	taken          []*net.IPNet
	chains         map[string]bool   // the hotspot's chains that exist, by "command table name"
	tops           map[string]string // what `-S` lists for a built-in chain, by "command table chain"
	owners         map[string]string // who a file was given to (chown), "user:group"
	keepX          bool              // -X never takes a chain out
	stuck          bool              // ip_forward cannot be turned off
	noP2P          bool              // wmtWifi takes S but no p2p0 comes
	wmt            []string          // what was written to wmtWifi
	wifiAPNoCreate bool              // wifiAPScript exits 0 without making ap0
	wifiAPDeadline time.Duration     // remaining deadline seen on ctx when wifiAPScript ran
	onWifiAP       func()            // optional hook run when wifiAPScript runs
	checks         int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		files: map[string][]byte{
			ipForward:                            []byte("0\n"),
			"/etc/resolv.conf":                   []byte("nameserver 192.0.2.53\nnameserver 100.100.100.100\n"),
			"/etc/passwd":                        []byte("root:x:0:0:root:/root:/bin/sh\ntecho5-dns:x:90:90:techo5-dns:/var/empty:/sbin/nologin\n"),
			"/etc/group":                         []byte("root:x:0:root\ninet:x:3003:avahi,techo5-dns\n"),
			"/sys/class/net/wlan0/phy80211/name": []byte("phy0\n"),
		},
		chains: map[string]bool{},
		tops:   map[string]string{},
		owners: map[string]string{},
		modes:  map[string]os.FileMode{},
		procs:  map[string]*fakeProc{},
	}
}

func (f *fakeHost) run(ctx context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	line := append([]string{name}, args...)
	f.cmds = append(f.cmds, line)
	if f.failCmd != "" && strings.Contains(strings.Join(line, " "), f.failCmd) {
		f.mu.Unlock()
		return "", errors.New("refused")
	}
	if name == wifiAPScript {
		if dl, ok := ctx.Deadline(); ok {
			f.wifiAPDeadline = time.Until(dl)
		}
		if !f.wifiAPNoCreate {
			f.noAP = false
			delete(f.files, wifiCfgFile)
		}
		hook := f.onWifiAP
		f.mu.Unlock()
		if hook != nil {
			hook()
		}
		return "", nil
	}
	defer f.mu.Unlock()
	switch strings.Join(line, " ") {
	case "iw dev wlan0 link":
		return "Connected to 02:00:00:00:00:01 (on wlan0)\n\tSSID: Example Inn\n\tfreq: 5180\n", nil
	case "iw phy phy0 info":
		return f.iwList, nil
	case "ip -4 route show default":
		return "default via 192.0.2.1 dev wlan0 metric 302\n", nil
	case "ip -4 route show dev wlan0 scope link":
		return "192.0.2.0/24 proto kernel src 192.0.2.40\n", nil
	case "ip -4 route get 192.0.2.53":
		return "192.0.2.53 dev wlan0 src 192.0.2.40 uid 0\n    cache\n", nil
	case "ip -4 route get 192.0.2.2":
		return "192.0.2.2 dev wlan0 src 192.0.2.40 uid 0\n    cache\n", nil
	case "ip -4 route get 100.100.100.100":
		return "100.100.100.100 dev tailscale0 table 52 src 100.64.0.10 uid 0\n    cache\n", nil
	}
	// iptables: the hotspot's chains made and taken out, and listed only while they are there.
	if (name == ipt || name == ip6t) && len(args) >= 2 {
		table, rest := "filter", args[1:]
		if len(rest) >= 2 && rest[0] == "-t" {
			table, rest = rest[1], rest[2:]
		}
		if len(rest) >= 2 {
			key := name + " " + table + " " + rest[1]
			switch rest[0] {
			case "-N":
				if f.chains[key] {
					return "", errors.New("chain already exists")
				}
				f.chains[key] = true
			case "-I", "-D":
				// A built-in chain the test lists: rules put in at the top, or taken out by number.
				l, ok := f.tops[key]
				if !ok {
					break
				}
				if rest[0] == "-I" && len(rest) >= 3 && rest[2] == "1" {
					f.tops[key] = insertTop(l, rest[1], strings.Join(rest[3:], " "))
				} else if rest[0] == "-D" && len(rest) == 3 {
					if n, err := strconv.Atoi(rest[2]); err == nil {
						f.tops[key] = deleteNth(l, rest[1], n)
					}
				}
			case "-X", "-F":
				if strings.HasPrefix(rest[1], "TECHO5-") && !f.chains[key] {
					return "", errors.New("no chain")
				}
				if rest[0] == "-X" && !f.keepX {
					delete(f.chains, key)
				}
			case "-S":
				if strings.HasPrefix(rest[1], "TECHO5-") {
					if !f.chains[key] {
						return "", errors.New("no chain")
					}
					return "", nil
				}
				if l, ok := f.tops[key]; ok {
					return l, nil
				}
				for _, t := range tops(defaultAP) {
					if t.cmd == name && t.table == table && t.chain == rest[1] {
						out := "-P " + t.chain + " ACCEPT\n"
						for _, o := range t.ours {
							out += "-A " + t.chain + " " + o + "\n"
						}
						return out + "-A " + t.chain + " -j ts-forward\n", nil
					}
				}
			}
		}
	}
	return "", nil
}

func (f *fakeHost) start(name string, args []string, line func(string)) (proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, append([]string{"start", name}, args...))
	if f.failCmd != "" && strings.Contains("start "+name, f.failCmd) {
		return nil, errors.New("refused")
	}
	p := &fakeProc{done: make(chan struct{})}
	f.procs[name] = p
	if name == "hostapd" && line != nil && !f.silent {
		go func() {
			line("ap0: interface state UNINITIALIZED->ENABLED")
			line("ap0: AP-ENABLED")
		}()
	}
	if name == "wpa_supplicant" && line != nil {
		go func() {
			line("Successfully initialized wpa_supplicant")
			line("Failed to set TX queue parameters for queue 0.")
			if !f.silent {
				line("p2p0: AP-ENABLED")
			}
		}()
	}
	return p, nil
}

func (f *fakeHost) read(path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b, nil
}

func (f *fakeHost) write(path string, b []byte, mode os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if path == ipForward && f.stuck && strings.TrimSpace(string(b)) == "0" {
		return nil
	}
	if path == wmtWifi {
		f.wmt = append(f.wmt, string(b))
		if !f.noP2P {
			f.files["/sys/class/net/"+p2pAP] = nil
		}
		return nil
	}
	f.files[path] = append([]byte(nil), b...)
	f.modes[path] = mode
	return nil
}

func (f *fakeHost) mkdir(path string, mode os.FileMode) error { return f.write(path, nil, mode) }

func (f *fakeHost) chown(path, user, group string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owners[path] = user + ":" + group
	return nil
}

func (f *fakeHost) removeAll(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for p := range f.files {
		if p == path || strings.HasPrefix(p, path+"/") {
			delete(f.files, p)
		}
	}
	return nil
}

func (f *fakeHost) exists(path string) bool {
	if path == "/sys/class/net/"+defaultAP {
		f.mu.Lock()
		defer f.mu.Unlock()
		return !f.noAP
	}
	_, err := f.read(path)
	return err == nil
}

func (f *fakeHost) have(string) bool { return true }

func (f *fakeHost) nets(string) []*net.IPNet { return f.taken }

func (f *fakeHost) endLeftover(pidFile, comm string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, comm)
}

func (f *fakeHost) hold(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = on
}

// commands is every command run, as lines.
func (f *fakeHost) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.cmds {
		out = append(out, strings.Join(c, " "))
	}
	return out
}

func (f *fakeHost) proc(name string) *fakeProc {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.procs[name]
}

type fakeProc struct {
	once    sync.Once
	done    chan struct{}
	stopped bool
}

func (p *fakeProc) stop() {
	p.stopped = true
	p.exit()
}

func (p *fakeProc) exit() { p.once.Do(func() { close(p.done) }) }

func (p *fakeProc) exited() <-chan struct{} { return p.done }

// insertTop puts rule first among chain's rules in a -S listing.
func insertTop(listing, chain, rule string) string {
	var out []string
	done := false
	for _, line := range strings.Split(strings.TrimRight(listing, "\n"), "\n") {
		if !done && strings.HasPrefix(line, "-A "+chain+" ") {
			out = append(out, "-A "+chain+" "+rule)
			done = true
		}
		out = append(out, line)
	}
	if !done {
		out = append(out, "-A "+chain+" "+rule)
	}
	return strings.Join(out, "\n") + "\n"
}

// deleteNth takes chain's rule number n out of a -S listing.
func deleteNth(listing, chain string, n int) string {
	var out []string
	i := 0
	for _, line := range strings.Split(strings.TrimRight(listing, "\n"), "\n") {
		if strings.HasPrefix(line, "-A "+chain+" ") {
			i++
			if i == n {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n") + "\n"
}
