package zigbee

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/web"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hapeers"
)

// errAbsent is what a real iptables -C ends with for a rule that is not there: exit code 1.
var errAbsent = exec.Command("sh", "-c", "exit 1").Run()

// tables is a stand-in for iptables: the rules it has, one string each. The whole package's tests run with
// one, so none ever touches the machine's own firewall.
type tables struct {
	mu     sync.Mutex
	rules  []string
	before func(op string) error // asked first; an error is the command's
}

func (f *tables) run(tool string, args ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	op, rest := args[0], slices.Clone(args[1:])
	if f.before != nil {
		if err := f.before(op); err != nil {
			return err
		}
	}
	if op == "-I" {
		if rest[1] != "1" {
			return errors.New("not first")
		}
		rest = slices.Delete(rest, 1, 2)
	}
	rule := tool + " " + strings.Join(rest, " ")
	i := slices.Index(f.rules, rule)
	switch {
	case op == "-I":
		f.rules = append(f.rules, rule)
	case i < 0:
		return errAbsent
	case op == "-D":
		f.rules = slices.Delete(f.rules, i, i+1)
	}
	return nil
}

func (f *tables) now() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(slices.Values(f.rules))
}

func (f *tables) flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules = nil
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "zigbee")
	if err != nil {
		panic(err)
	}
	doorRecord = filepath.Join(dir, "doors")
	iptables = new(tables).run
	lookNeighbors = func() (neighbors, error) { return neighbors{}, nil }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func useTables(t *testing.T) *tables {
	f := new(tables)
	run, rec := iptables, doorRecord
	iptables, doorRecord = f.run, filepath.Join(t.TempDir(), "run", "doors")
	t.Cleanup(func() { iptables, doorRecord = run, rec })
	return f
}

const (
	door7 = "iptables-legacy INPUT -i wlan0 -p tcp -s 198.51.100.7 --dport 6638 -j ACCEPT"
	door8 = "iptables-legacy INPUT -i wlan0 -p tcp -s 198.51.100.8 --dport 6638 -j ACCEPT"
	doorV = "ip6tables-legacy INPUT -i wlan0 -p tcp -s 2001:db8::7 --dport 6638 -j ACCEPT"
)

var (
	addr7 = netip.MustParseAddr("198.51.100.7")
	addr8 = netip.MustParseAddr("198.51.100.8")
	addrV = netip.MustParseAddr("2001:db8::7")
)

func (f *tables) want(t *testing.T, when string, rules ...string) {
	t.Helper()
	if got := f.now(); !slices.Equal(got, rules) {
		t.Errorf("%s: %q, want %q", when, got, rules)
	}
}

func TestDoors(t *testing.T) {
	f := useTables(t)
	var d doors
	d.leftovers()
	if !d.set([]netip.Addr{addr7, addrV}) {
		t.Error("not let in")
	}
	f.want(t, "opened", doorV, door7)
	d.set([]netip.Addr{addr7, addrV})
	f.want(t, "opened again", doorV, door7)
	f.flush()
	d.set([]netip.Addr{addr7, addrV})
	f.want(t, "after the firewall ran again", doorV, door7)
	d.set([]netip.Addr{addr8})
	f.want(t, "another address", door8)

	// The daemon was killed. The next takes the rule away.
	var next doors
	next.leftovers()
	next.set(nil)
	f.want(t, "the next daemon")
	if _, err := os.Stat(doorRecord); err == nil {
		t.Error("the record is still there")
	}
}

// The record names a rule before it is there.
func TestARuleIsRecordedFirst(t *testing.T) {
	f := useTables(t)
	f.before = func(op string) error {
		if b, _ := os.ReadFile(doorRecord); op == "-I" && !strings.Contains(string(b), addr7.String()) {
			t.Errorf("added with %q in the record", b)
		}
		return nil
	}
	var d doors
	d.leftovers()
	d.set([]netip.Addr{addr7})
	f.want(t, "opened", door7)
}

// A rule that would not go is remembered, and goes the next time.
func TestARuleThatWillNotGo(t *testing.T) {
	f := useTables(t)
	var d doors
	d.leftovers()
	d.set([]netip.Addr{addr7})
	f.before = func(op string) error {
		if op == "-D" {
			return errors.New("busy")
		}
		return nil
	}
	d.set(nil)
	f.before = nil
	var next doors
	next.leftovers()
	next.set(nil)
	f.want(t, "tried again")
}

// Not being able to look is not the same as the rule being gone: the lock held, or the tool too slow.
func TestARuleThatCannotBeLookedAt(t *testing.T) {
	busy := exec.Command("sh", "-c", "exit 4").Run()
	for name, err := range map[string]error{"busy": busy, "too slow": context.DeadlineExceeded, "killed": exec.Command("sh", "-c", "kill -9 $$").Run()} {
		t.Run(name, func(t *testing.T) {
			f := useTables(t)
			var d doors
			d.leftovers()
			d.set([]netip.Addr{addr7})
			f.before = func(string) error { return err }
			for range 6 {
				if d.set([]netip.Addr{addr7}) {
					t.Error("said to be let in, and nobody knows")
				}
			}
			d.set(nil)
			f.want(t, "while it can't be looked at", door7)
			f.before = nil
			if b, _ := os.ReadFile(doorRecord); !strings.Contains(string(b), addr7.String()) {
				t.Errorf("the rule is there and the record is %q", b)
			}
			d.set(nil)
			f.want(t, "afterward")
		})
	}
	// A look that fails once must not add the rule a second time.
	f := useTables(t)
	var d doors
	d.leftovers()
	d.set([]netip.Addr{addr7})
	f.before = func(op string) error {
		if op == "-C" {
			return busy
		}
		return nil
	}
	d.set([]netip.Addr{addr7})
	f.want(t, "looked at in vain", door7)
}

// The rules follow the switch and who may connect, and an earlier daemon's go even with the radio off.
func TestTheDoorsFollow(t *testing.T) {
	quickTimes(t)
	f := useTables(t)
	was := doorsAgain
	doorsAgain = 20 * time.Millisecond
	t.Cleanup(func() { doorsAgain = was })
	t.Cleanup(hapeers.Default.Forget)
	var old doors
	old.leftovers()
	old.set([]netip.Addr{addrV})

	path, _ := program(t, "", echoes)
	z, _ := feature(t, path)
	until := func(when string, rules ...string) {
		t.Helper()
		eventually(t, when, func() bool { return slices.Equal(f.now(), rules) })
	}
	until("an earlier daemon's rule gone")
	left := hapeers.Default.Joined(&net.TCPAddr{IP: net.IP(addr7.AsSlice())})
	defer left()
	time.Sleep(50 * time.Millisecond)
	f.want(t, "off")
	z.on.OnCommand(true)
	until("on", door7)
	if err := z.SetAddress(addr8.String()); err != nil {
		t.Fatal(err)
	}
	until("one more address", door7, door8)
	f.flush()
	until("the firewall run again", door7, door8)
	if err := z.SetAddress(""); err != nil {
		t.Fatal(err)
	}
	until("the address taken away", door7)
	hapeers.Default.Forget()
	until("a new key")
	left = hapeers.Default.Joined(&net.TCPAddr{IP: net.IP(addr7.AsSlice())})
	defer left()
	until("Home Assistant back", door7)

	f.mu.Lock()
	f.rules = nil
	f.before = func(string) error { return errors.New("no iptables") }
	f.mu.Unlock()
	z.shows(t, sayShut)
	f.mu.Lock()
	f.before = nil
	f.mu.Unlock()
	z.shows(t, stateWaiting)
	z.on.OnCommand(false)
	z.shows(t, stateOff)
	until("off again")
}

// A tailnet's addresses get no rule: the server would only turn them away.
func TestNoDoorForATailnet(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	up, nets := web.TailscaleUp, web.LocalNets
	web.TailscaleUp = func() bool { return true }
	web.LocalNets = func() (bool, []netip.Prefix) { return true, nil }
	t.Cleanup(func() { web.TailscaleUp, web.LocalNets = up, nets })
	t.Cleanup(hapeers.Default.Forget)
	hapeers.Default.Joined(&net.TCPAddr{IP: net.ParseIP("100.64.0.10")})
	hapeers.Default.Joined(&net.TCPAddr{IP: net.IP(addr7.AsSlice())})
	if err := config.Set().Zigbee().Address("100.64.0.11"); err != nil {
		t.Fatal(err)
	}
	if got, _ := addresses(); !slices.Equal(got, []netip.Addr{addr7}) {
		t.Errorf("rules for %v, want %v alone", got, addr7)
	}
}

// The device left its Home Assistant (feature/api, leave.go): the setting is off and the addresses are
// forgotten, and the radio is off and shut with no restart.
func TestLeavingHomeAssistantShutsTheRadio(t *testing.T) {
	quickTimes(t)
	f := useTables(t)
	t.Cleanup(hapeers.Default.Forget)
	path, _ := program(t, "", echoes)
	z, addr := feature(t, path)
	left := hapeers.Default.Joined(&net.TCPAddr{IP: net.ParseIP("127.0.0.1")})
	defer left()
	z.on.OnCommand(true)
	z.shows(t, stateWaiting)
	c, err := net.Dial("tcp", opened(t, addr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	z.shows(t, stateInUse)
	_ = config.Set().Zigbee().On(false)
	hapeers.Default.Forget()
	z.shows(t, stateOff)
	eventually(t, "no rule left", func() bool { return len(f.now()) == 0 })
	if z.on.Get() {
		t.Error("the switch still says on")
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Errorf("the client still has the radio: %v", err)
	}
}
