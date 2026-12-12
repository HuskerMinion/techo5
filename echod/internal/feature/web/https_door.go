package web

import (
	"context"
	"log/slog"
	"os/exec"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"
)

// The firewall for the TLS port, opened by the daemon while the listener is up and closed with it (as the
// add-ons' ports and AirPlay 2's are: feature/addons/firewall.go, feature/streaming/airplay2_door.go), so
// it does not depend on the image's firewall script, which a Dot does not share and which changes only
// with a whole image. Wi-Fi only, in a chain of its own jumped to from the top of INPUT, ahead of the
// image's chain and the drop it ends in, for IPv4 and IPv6. The tailnet is not given it: a request from
// away gets nothing here (tailnetGate). Everything is idempotent, and the chain is emptied and removed
// when the listener closes and when it is opened afresh.

const (
	doorChain = "TECHO5-WEBTLS"
	doorIface = "wlan0"
)

var doorTools = []string{"iptables-legacy", "ip6tables-legacy"}

// doorRun runs one iptables command; a variable, for tests. -w waits for the tables' lock.
var doorRun = func(tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tool, append([]string{"-w"}, args...)...).Run()
}

// doorOutput is doorRun that returns what the command wrote; a variable, for tests.
var doorOutput = func(tool string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, tool, append([]string{"-w"}, args...)...).Output()
	return string(out), err
}

// doorOn is whether the daemon runs where there is a firewall of its own to change: not in the Panel's
// Android app. A variable, for tests.
var doorOn = func() bool { return runtime.GOOS != "android" }

func doorJump() []string { return []string{"INPUT", "-i", doorIface, "-j", doorChain} }

func doorRule() []string {
	return []string{doorChain, "-p", "tcp", "--dport", strconv.Itoa(TLSPort), "-j", "ACCEPT"}
}

// httpsDoor opens the TLS port in the firewall (open) or shuts it, for IPv4 and IPv6 alike.
func httpsDoor(open bool) error {
	if !doorOn() {
		return nil
	}
	var v4, v6 error
	for _, t := range doorTools {
		if !open {
			for range 4 { // every copy of the jump, should one have gone in twice
				if doorRun(t, append([]string{"-D"}, doorJump()...)...) != nil {
					break
				}
			}
			_ = doorRun(t, "-F", doorChain)
			_ = doorRun(t, "-X", doorChain)
			continue
		}
		if err := doorRun(t, "-N", doorChain); err != nil && doorRun(t, "-L", doorChain) != nil && t == doorTools[0] {
			v4 = err // not made and not there: no tool, or no rights
		}
		fail := func(err error) {
			if err == nil {
				return
			}
			// IPv4 is what the page is reached by: its failure is the caller's, said once there (doorCheck).
			// A missing IPv6 tool is said once here and let be.
			if t == doorTools[0] {
				v4 = err
			} else if v6 == nil {
				v6 = err
			}
		}
		if doorRun(t, append([]string{"-C"}, doorRule()...)...) != nil {
			fail(doorRun(t, append([]string{"-A"}, doorRule()...)...))
		}
		if doorRun(t, append([]string{"-C"}, doorJump()...)...) != nil {
			fail(doorRun(t, "-I", "INPUT", "1", "-i", doorIface, "-j", doorChain))
		}
	}
	if v6 == nil {
		doorV6Failed.Store(false)
	} else if !doorV6Failed.Swap(true) {
		slog.Warn("web port over TLS: the firewall did not open it for IPv6", "tool", doorTools[1], "err", v6)
	}
	return v4
}

// doorV6Failed is whether the last opening of the IPv6 door failed, so the failure is said once and
// not every round; an opening that works clears it.
var doorV6Failed atomic.Bool
