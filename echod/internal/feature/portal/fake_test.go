package portal

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
)

// fakeHost is a device for the tests: it records every command and process, keeps its files in memory,
// and fails a command, or brings hostapd up or not, as a test says.
type fakeHost struct {
	mu      sync.Mutex
	cmds    [][]string
	files   map[string][]byte
	modes   map[string]os.FileMode
	procs   map[string]*fakeProc
	held    bool
	ended   []string
	noAP    bool   // ap0 is not there
	silent  bool   // hostapd never says AP-ENABLED
	failCmd string // a command line containing this fails
	taken   []*net.IPNet
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		files: map[string][]byte{
			ipForward:          []byte("0\n"),
			"/etc/resolv.conf": []byte("nameserver 192.0.2.53\n"),
		},
		modes: map[string]os.FileMode{},
		procs: map[string]*fakeProc{},
	}
}

func (f *fakeHost) run(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := append([]string{name}, args...)
	f.cmds = append(f.cmds, line)
	if f.failCmd != "" && strings.Contains(strings.Join(line, " "), f.failCmd) {
		return "", errors.New("refused")
	}
	switch strings.Join(line, " ") {
	case "iw dev wlan0 link":
		return "Connected to 02:00:00:00:00:01 (on wlan0)\n\tSSID: Example Inn\n\tfreq: 5180\n", nil
	case "ip -4 route show default":
		return "default via 192.0.2.1 dev wlan0\n", nil
	case ipt + " -w -S FORWARD":
		return "-P FORWARD ACCEPT\n-A FORWARD -j " + chainFwd + "\n", nil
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
	f.files[path] = append([]byte(nil), b...)
	f.modes[path] = mode
	return nil
}

func (f *fakeHost) mkdir(path string) error { return f.write(path, nil, 0o700) }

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
	if path == "/sys/class/net/"+apIface {
		return !f.noAP
	}
	_, err := f.read(path)
	return err == nil
}

func (f *fakeHost) have(string) bool { return true }

func (f *fakeHost) nets() []*net.IPNet { return f.taken }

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
