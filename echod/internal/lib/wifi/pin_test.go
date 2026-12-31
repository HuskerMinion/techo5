package wifi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// pinSupplicant is a wpa_cli that keeps the pins it is given and writes down what else it is asked. saved
// is network 0's pin at the start, 1 is disabled, 2 is kept to one access point by the configuration.
func pinSupplicant(t *testing.T) (asked func() []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
D=` + dir + `
shift 4
case "$1" in
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tHome\t%s\t[CURRENT]\n1\tOff\tany\t[DISABLED]\n2\tFixed\t02:00:00:00:00:09\t\n' "$(cat $D/pin 2>/dev/null || echo any)"
	;;
scan_results)
	printf 'bssid / frequency / signal level / flags / ssid\n'
	printf '02:00:00:00:00:01\t2462\t-25\t[ESS]\tHome\n02:00:00:00:00:02\t5785\t-44\t[ESS]\tHome\n'
	printf '02:00:00:00:00:03\t5180\t-55\t[ESS]\tHome\n02:00:00:00:00:04\t5180\t-20\t[ESS]\tOther\n'
	printf '02:00:00:00:00:05\t5180\t-20\t[ESS]\tOff\n02:00:00:00:00:09\t5180\t-20\t[ESS]\tFixed\n'
	;;
*)
	echo "$*" >> $D/asked
	[ "$1" = set_network ] && echo "$4" > $D/pin
	[ "$1" = bssid_ignore ] && { echo FAIL; exit 0; }
	echo OK
	;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "wpa_cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() { ourPin.network, ourPin.bssid = "", "" })
	return func() []string {
		b, _ := os.ReadFile(filepath.Join(dir, "asked"))
		_ = os.Remove(filepath.Join(dir, "asked"))
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

func TestPinNextTakesTheLastJoinedThenTheStrongest(t *testing.T) {
	asked := pinSupplicant(t)
	ctx, tried := context.Background(), map[string]bool{}
	for i, want := range []struct {
		ap    AP
		bssid string
	}{{AP{5180, -55}, "02:00:00:00:00:03"}, {AP{2462, -25}, "02:00:00:00:00:01"}, {AP{5785, -44}, "02:00:00:00:00:02"}} {
		ap, err := PinNext(ctx, "02:00:00:00:00:03", tried)
		if err != nil || ap != want.ap {
			t.Fatalf("try %d: %+v, %v; want %+v", i+1, ap, err, want.ap)
		}
		cmds := []string{"set_network 0 bssid " + want.bssid, "bssid_ignore clear", "reassociate"}
		if i > 0 {
			cmds = append([]string{"set_network 0 bssid any"}, cmds...)
		}
		if got := asked(); !slices.Equal(got, cmds) {
			t.Fatalf("try %d asked %q, want %q", i+1, got, cmds)
		}
	}
	if _, err := PinNext(ctx, "", tried); !errors.Is(err, ErrNoOther) {
		t.Errorf("after the last one: %v, want ErrNoOther", err)
	}
	asked()

	// Any reassociation a watcher asks for lets the pin go; the configuration's own stays.
	if err := Reassociate(ctx); err != nil {
		t.Fatal(err)
	}
	if got := asked(); !slices.Equal(got, []string{"set_network 0 bssid any", "reassociate"}) {
		t.Errorf("Reassociate asked %q", got)
	}
	if err := Unpin(ctx); err != nil {
		t.Fatal(err)
	}
	if got := asked(); !slices.Equal(got, []string{"reassociate"}) {
		t.Errorf("Unpin with no pin asked %q", got)
	}
}

func TestPinNextGivesWay(t *testing.T) {
	asked := pinSupplicant(t)
	Hold("test", true)
	defer Hold("test", false)
	if _, err := PinNext(context.Background(), "", map[string]bool{}); !errors.Is(err, ErrHeld) {
		t.Errorf("PinNext while held = %v, want ErrHeld", err)
	}
	if got := asked(); !slices.Equal(got, []string{""}) {
		t.Errorf("asked %q while held", got)
	}
}
