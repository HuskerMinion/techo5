package wifi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func withConf(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	old := Conf
	Conf = dir + "/wpa_supplicant.conf"
	t.Cleanup(func() { Conf = old })
	if body != "" {
		if err := os.WriteFile(Conf, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Joining a network keeps the ones already saved: a device set up here still joins the network it is
// taken to, and the one it came from is still there to come back to.
func TestJoiningKeepsTheNetworksAlreadySaved(t *testing.T) {
	withConf(t, conf([]string{block("Home", "hunter2hunter"), block("Cafe", "")}))

	kept := []string{block("Theirs", "another-one")}
	for _, b := range blocks(readConf(t)) {
		if ssidOf(b) != "Theirs" {
			kept = append(kept, b)
		}
	}
	if err := os.WriteFile(Conf, []byte(conf(kept)), 0o600); err != nil {
		t.Fatal(err)
	}

	got := Saved()
	want := []string{"Theirs", "Home", "Cafe"}
	if len(got) != len(want) {
		t.Fatalf("saved %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("saved %v, want %v: the one just asked for comes first", got, want)
		}
	}
}

// A name with a quote in it survives being written and read back.
func TestAnAwkwardNameSurvivesTheRoundTrip(t *testing.T) {
	withConf(t, conf([]string{block(`Bob"s "Wi-Fi`, "passphrase1")}))
	if got := Saved(); len(got) != 1 || got[0] != `Bob"s "Wi-Fi` {
		t.Errorf("saved %q, want the name it was given back", got)
	}
}

// Forgetting takes one out and leaves the rest alone, header and all.
func TestForgettingLeavesTheRestAlone(t *testing.T) {
	withConf(t, conf([]string{block("Home", "hunter2hunter"), block("Cafe", "")}))
	var kept []string
	for _, b := range blocks(readConf(t)) {
		if ssidOf(b) != "Home" {
			kept = append(kept, b)
		}
	}
	if err := os.WriteFile(Conf, []byte(conf(kept)), 0o600); err != nil {
		t.Fatal(err)
	}
	body := readConf(t)
	if !strings.Contains(body, "ctrl_interface=") || !strings.Contains(body, "update_config=0") {
		t.Error("the header the boot scripts expect did not survive")
	}
	if got := Saved(); len(got) != 1 || got[0] != "Cafe" {
		t.Errorf("saved %v, want Cafe alone", got)
	}
}

// A stanza this code did not write — one with settings of its own — is kept as it was.
func TestAStanzaWeDidNotWriteIsKept(t *testing.T) {
	hand := "network={\n\tssid=\"Office\"\n\tkey_mgmt=WPA-EAP\n\tidentity=\"someone\"\n}\n"
	withConf(t, conf([]string{hand, block("Home", "hunter2hunter")}))
	var kept []string
	for _, b := range blocks(readConf(t)) {
		if ssidOf(b) != "Home" {
			kept = append(kept, b)
		}
	}
	if err := os.WriteFile(Conf, []byte(conf(kept)), 0o600); err != nil {
		t.Fatal(err)
	}
	if body := readConf(t); !strings.Contains(body, "key_mgmt=WPA-EAP") || !strings.Contains(body, `identity="someone"`) {
		t.Errorf("a hand-written network lost its settings:\n%s", body)
	}
}

func readConf(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(Conf)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A name and a passphrase are written into wpa_supplicant.conf as quoted values, and that file is
// read a line at a time: a newline inside one ends its line and everything after it is read as
// configuration nobody asked for. The setup page takes whatever somebody types into the "other
// network" box, so the value is refused here before anything is written.
func TestJoinRefusesALineEndingInAValue(t *testing.T) {
	withConf(t, "")

	injected := "Home\nnetwork={\n\tssid=\"Theirs\"\n\tkey_mgmt=NONE\n}"
	if err := Join(context.Background(), injected, "hunter2hunter"); err == nil {
		t.Error("a network name carrying a line ending was written to the configuration")
	}
	if err := Join(context.Background(), "Home", "hunter2\rhunter"); err == nil {
		t.Error("a passphrase carrying a carriage return was written to the configuration")
	}

	if _, err := os.Stat(Conf); !os.IsNotExist(err) {
		t.Errorf("the configuration was written for a value that was refused: %v", err)
	}
}

// The key written for a passphrase is the one WPA makes of it. These two pairs are the worked
// examples in IEEE 802.11i's Annex H, so they say the derivation is the standard one and not
// something that merely round-trips through this package.
func TestThePassphraseBecomesTheKeyWPADerives(t *testing.T) {
	for _, c := range []struct {
		ssid, passphrase, key string
	}{
		{"IEEE", "password", "f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e"},
		{"ThisIsASSID", "ThisIsAPassword", "0dc0d6eb90555ed6419756b9a15ec3e3209b63df707dd508d14581f8982721af"},
	} {
		if got := psk(c.ssid, c.passphrase); got != c.key {
			t.Errorf("psk(%q, %q) = %s, want %s", c.ssid, c.passphrase, got, c.key)
		}
	}
}

// A quote or a backslash in a name or a passphrase is what the old escaping got wrong: it wrote \"
// and \\, which wpa_supplicant does not undo, so the radio was handed a passphrase with a backslash
// in it that nobody had typed and the person was told their password was wrong. Nothing in the file
// is quoted now, and the values read back byte for byte.
func TestAwkwardValuesAreWrittenSoTheSupplicantReadsThemBack(t *testing.T) {
	for _, c := range []struct{ name, ssid, passphrase string }{
		{"a quote in the passphrase", "Home", `pass"word`},
		{"a backslash in the passphrase", "Home", `pass\word`},
		{"both in the name", `Bob"s \ Wi-Fi`, "hunter2hunter"},
		{"a plain one", "Home", "hunter2hunter"},
		{"an open network", "Cafe", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := conf([]string{block(c.ssid, c.passphrase)})
			if strings.ContainsAny(body, "\"\\") {
				t.Errorf("a quote or a backslash reached the configuration:\n%s", body)
			}
			got := blocks(body)
			if len(got) != 1 {
				t.Fatalf("read %d networks out of\n%s", len(got), body)
			}
			if name := ssidOf(got[0]); name != c.ssid {
				t.Errorf("the name read back as %q, want %q", name, c.ssid)
			}
			// What wpa_supplicant would make of the key line, read the way it reads it.
			want := "key_mgmt=NONE"
			if c.passphrase != "" {
				want = "psk=" + psk(c.ssid, c.passphrase)
			}
			if !strings.Contains(body, "\t"+want+"\n") {
				t.Errorf("the key line is not %q:\n%s", want, body)
			}
		})
	}
}

// A plain network is written the way the boot script writes it, and nothing about that changed:
// the header, the name in hex, the key, one setting to a line.
func TestAPlainNetworkIsWrittenAsTheBootScriptWritesIt(t *testing.T) {
	want := "ctrl_interface=" + ctrlDir + "\nupdate_config=0\n" +
		"network={\n\tssid=486f6d65\n\tscan_ssid=1\n\tpsk=" + psk("Home", "hunter2hunter") + "\n}\n"
	if got := conf([]string{block("Home", "hunter2hunter")}); got != want {
		t.Errorf("wrote\n%s\nwant\n%s", got, want)
	}
}

// A file written before this package used hex still reads, so an update does not lose the network
// the device is on. A quoted value is what the supplicant makes of it: verbatim to the last quote.
func TestAQuotedConfigurationStillReads(t *testing.T) {
	body := "ctrl_interface=/run/wpa\nupdate_config=0\n" +
		"network={\n\tssid=\"Home\"\n\tpsk=\"hunter2hunter\"\n}\n" +
		"network={\n\tbssid=00:11:22:33:44:55\n\tssid=\"Cafe\"\n\tkey_mgmt=NONE\n}\n"
	withConf(t, body)
	got := Saved()
	want := []string{"Home", "Cafe"}
	if len(got) != len(want) {
		t.Fatalf("saved %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("saved %v, want %v (bssid= is not ssid=)", got, want)
		}
	}
}

// wpa_cli exits 0 on a refusal, so the reply is where a refusal has to be read.
func TestAFailReplyIsARefusal(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"OK\n", ""},
		{"FAIL\n", "FAIL"},
		{"FAIL-BUSY\n", "FAIL-BUSY"},
		{"bssid / frequency / signal level / flags / ssid\n00:11:22:33:44:55\t2412\t-40\t[WPA2-PSK-CCMP]\tFAIL\n", ""},
	} {
		if got := refusal(c.out); got != c.want {
			t.Errorf("refusal(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

// The supplicant prints a name with the awkward characters escaped, so the name it reports has to be
// brought back to plain text before it is compared with the one that was asked for.
func TestANameFromTheSupplicantIsReadBackPlain(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"Home", "Home"},
		{`Bob\"s \\ Wi-Fi`, `Bob"s \ Wi-Fi`},
		{`Caf\xc3\xa9`, "Café"},
		{`one\ttwo`, "one\ttwo"},
		{`Garden\xf0\x9f\x8c\xbb\xf0\x9f\x8c\xb5\xf0\x9f\x8c\xb4\xf0\x9f\x8c\x88`, "Garden🌻🌵🌴🌈"},
		{`Studio-\xe5\xae\xb6\xe5\xba\xad\xe7\xbd\x91\xe7\xbb\x9c`, "Studio-家庭网络"},
		{`foo\x5`, "foox5"},
	} {
		if got := decodeName(c.out); got != c.want {
			t.Errorf("decodeName(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

// Scan results arrive with the same printf_encode escaping as status and list_networks, so UTF-8
// names (such as emoji or CJK) must be unescaped before display or Join length checks, and hidden
// zeroed SSIDs must be skipped.
func TestScanDecodesEscapedNames(t *testing.T) {
	out := strings.Join([]string{
		"bssid / frequency / signal level / flags / ssid",
		`02:00:00:00:00:01	5180	-52	[WPA2-PSK-CCMP][ESS]	Garden\xf0\x9f\x8c\xbb\xf0\x9f\x8c\xb5\xf0\x9f\x8c\xb4\xf0\x9f\x8c\x88` + "\r",
		`02:00:00:00:00:02	5240	-75	[WPA2-PSK-CCMP][ESS]	Studio-\xe5\xae\xb6\xe5\xba\xad\xe7\xbd\x91\xe7\xbb\x9c`,
		`02:00:00:00:00:03	2412	-58	[WPA2-PSK-CCMP][ESS]	Studio-\xe5\xae\xb6\xe5\xba\xad\xe7\xbd\x91\xe7\xbb\x9c`,
		`02:00:00:00:00:04	2437	-65	[WPA2-EAP-CCMP][ESS]	Bob\"s \\ Wi-Fi`,
		"02:00:00:00:00:05\t2462\t-70\t[ESS]\tCafe\r",
		`02:00:00:00:00:06	2422	-60	[WPA2-PSK-CCMP][ESS]	\x00\x00\x00\x00\x00\x00\x00\x00`,
		"02:00:00:00:00:07\t5200\t-61\t[WPA2-PSK-CCMP][ESS]\t",
		"02:00:00:00:00:08\t5220\t-62\t[WPA2-PSK-CCMP][ESS]\t   ",
	}, "\n")

	got := parseScan(out)
	want := []Network{
		{SSID: "Garden🌻🌵🌴🌈", Signal: -52, Secured: true},
		{SSID: "Studio-家庭网络", Signal: -58, Secured: true},
		{SSID: `Bob"s \ Wi-Fi`, Signal: -65, Secured: true, Enterprise: true},
		{SSID: "Cafe", Signal: -70},
	}
	if len(got) != len(want) {
		t.Fatalf("parseScan returned %d networks (%+v), want %d (%+v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if err := checkName(got[0].SSID); err != nil {
		t.Errorf("checkName(%q) unexpected error: %v", got[0].SSID, err)
	}
	if back := ssidOf(blocks(conf([]string{block(got[0].SSID, "hunter2hunter")}))[0]); back != got[0].SSID {
		t.Errorf("round-trip SSID = %q, want %q", back, got[0].SSID)
	}
}

// A network forgotten leaves the file and the copy Join keeps, with a supplicant that says yes to
// everything, and the file is replaced whole (#384).
func TestForgetRemovesItFromTheFileAndTheCopy(t *testing.T) {
	withConf(t, conf([]string{block("MAIN", "hunter2hunter"), block("OLD-IOT", "another-one")}))
	if err := os.WriteFile(Conf+".prev", []byte(conf([]string{block("OLD-IOT", "another-one")})), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(bin+"/wpa_cli", []byte("#!/bin/sh\necho OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := Forget(context.Background(), "OLD-IOT"); err != nil {
		t.Fatal(err)
	}
	if got := Saved(); len(got) != 1 || got[0] != "MAIN" {
		t.Errorf("saved %v, want MAIN alone", got)
	}
	prev, _ := os.ReadFile(Conf + ".prev")
	if strings.Contains(string(prev), "network={") {
		t.Errorf("the copy still holds a network:\n%s", prev)
	}
	if _, err := os.Stat(Conf + ".tmp"); err == nil {
		t.Error("a temporary file was left behind")
	}
}

// Every network written asks the supplicant to probe for its name, which is the only way a hidden
// network is ever joined (techo5-dot#47); a visible one is joined the same. Open or secured.
func TestEveryBlockProbesForItsName(t *testing.T) {
	for _, pass := range []string{"", "hunter2hunter"} {
		if b := block("Hidden", pass); !strings.Contains(b, "\n\tscan_ssid=1\n") {
			t.Errorf("block with passphrase %q has no scan_ssid=1:\n%s", pass, b)
		}
	}
}

// Multiple saved networks get descending priorities so the supplicant keeps the network most
// recently joined ahead of older ones, updates priorities without duplicating them when reordered,
// and drops the priority line again when only one network remains.
func TestSavedNetworksGetDescendingPriority(t *testing.T) {
	first := blocks(conf([]string{block("Home5", "hunter2hunter"), block("Home24", "hunter2hunter")}))
	if len(first) != 2 {
		t.Fatalf("read %d networks, want 2", len(first))
	}
	if got := setting(first[0], "priority"); got != "2" {
		t.Errorf("first network priority = %q, want 2:\n%s", got, first[0])
	}
	if got := setting(first[1], "priority"); got != "1" {
		t.Errorf("second network priority = %q, want 1:\n%s", got, first[1])
	}

	reordered := blocks(conf(append([]string{block("Cafe", "")}, first...)))
	want := []struct{ ssid, prio string }{
		{"Cafe", "3"},
		{"Home5", "2"},
		{"Home24", "1"},
	}
	if len(reordered) != len(want) {
		t.Fatalf("read %d networks after reorder, want %d", len(reordered), len(want))
	}
	for i, w := range want {
		if got := ssidOf(reordered[i]); got != w.ssid {
			t.Errorf("network %d ssid = %q, want %q", i, got, w.ssid)
		}
		if got := setting(reordered[i], "priority"); got != w.prio {
			t.Errorf("network %d (%s) priority = %q, want %q:\n%s", i, w.ssid, got, w.prio, reordered[i])
		}
		if n := strings.Count(reordered[i], "priority="); n != 1 {
			t.Errorf("network %d (%s) has %d priority lines, want 1:\n%s", i, w.ssid, n, reordered[i])
		}
	}

	if single := conf([]string{reordered[0]}); strings.Contains(single, "priority=") {
		t.Errorf("a single network kept a priority line:\n%s", single)
	}
}

// Failing a join on any path — reconfigure refusing, select_network failing, ctx canceled
// mid-wait, or timing out — puts the previous configuration back (or writes a minimal header-only
// configuration when there was none) and reconfigures the supplicant with a fresh context so an
// unverified network never stays at top priority.
func TestJoinRestoresConfOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	orig := conf([]string{block("Home", "hunter2hunter"), block("Backup", "another-one")})

	setup := func(t *testing.T, initial, script string) (string, string) {
		t.Helper()
		withConf(t, initial)
		dir := t.TempDir()
		logPath := filepath.Join(dir, "wpa_cli.log")
		t.Setenv("FAKE_WPA_LOG", logPath)
		t.Setenv("FAKE_WPA_DIR", dir)
		t.Setenv("FAKE_WPA_CONF", Conf)
		full := "#!/bin/sh\nshift 4\nprintf '%s\\n' \"$*\" >> \"$FAKE_WPA_LOG\"\n" + script
		if err := os.WriteFile(filepath.Join(dir, "wpa_cli"), []byte(full), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		return dir, logPath
	}

	readLog := func(t *testing.T, path string) []string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}

	assertConfAtRollback := func(t *testing.T, dir, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "conf-at-reconf"))
		if err != nil {
			t.Fatalf("rollback reconfigure did not run: %v", err)
		}
		if string(b) != want {
			t.Errorf("Conf when rollback reconfigure ran:\n%s\nwant:\n%s", b, want)
		}
	}

	t.Run("reconfigure fails", func(t *testing.T) {
		dir, logPath := setup(t, orig, `
case "$1" in
reconfigure)
	if [ ! -e "$FAKE_WPA_DIR/reconf1" ]; then
		: > "$FAKE_WPA_DIR/reconf1"
		echo FAIL
		exit 0
	fi
	cp "$FAKE_WPA_CONF" "$FAKE_WPA_DIR/conf-at-reconf"
	echo OK
	;;
*)
	echo OK
	;;
esac
`)
		if err := Join(context.Background(), "Unverified", "wrongpass"); err == nil {
			t.Fatal("Join succeeded when reconfigure failed")
		}
		if got := readConf(t); got != orig {
			t.Errorf("Conf not restored after reconfigure failure:\n%s\nwant:\n%s", got, orig)
		}
		log := readLog(t, logPath)
		if len(log) != 2 || log[0] != "reconfigure" || log[1] != "reconfigure" {
			t.Errorf("wpa_cli log = %q, want two reconfigure calls", log)
		}
		assertConfAtRollback(t, dir, orig)
	})

	t.Run("select_network fails", func(t *testing.T) {
		dir, logPath := setup(t, orig, `
case "$1" in
reconfigure)
	cp "$FAKE_WPA_CONF" "$FAKE_WPA_DIR/conf-at-reconf"
	echo OK
	;;
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tUnverified\tany\t\n1\tHome\tany\t\n'
	;;
select_network)
	echo FAIL
	;;
*)
	echo OK
	;;
esac
`)
		if err := Join(context.Background(), "Unverified", "wrongpass"); err == nil {
			t.Fatal("Join succeeded when select_network failed")
		}
		if got := readConf(t); got != orig {
			t.Errorf("Conf not restored after select_network failure:\n%s\nwant:\n%s", got, orig)
		}
		log := readLog(t, logPath)
		if len(log) != 4 || log[2] != "select_network 0" || log[3] != "reconfigure" {
			t.Errorf("wpa_cli log = %q, want rollback reconfigure after select_network", log)
		}
		assertConfAtRollback(t, dir, orig)
	})

	t.Run("context canceled mid-wait", func(t *testing.T) {
		oldPoll := joinPoll
		joinPoll = 5 * time.Second
		t.Cleanup(func() { joinPoll = oldPoll })

		dir, logPath := setup(t, orig, `
case "$1" in
reconfigure)
	cp "$FAKE_WPA_CONF" "$FAKE_WPA_DIR/conf-at-reconf"
	echo OK
	;;
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tUnverified\tany\t\n1\tHome\tany\t\n'
	;;
select_network)
	echo OK
	;;
status)
	: > "$FAKE_WPA_DIR/in-wait"
	echo "wpa_state=SCANNING"
	;;
*)
	echo OK
	;;
esac
`)
		parent, stopParent := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopParent()
		ctx, cancel := context.WithCancel(parent)
		defer cancel()

		done := make(chan struct{})
		defer close(done)
		go func() {
			marker := filepath.Join(dir, "in-wait")
			for {
				if _, err := os.Stat(marker); err == nil {
					cancel()
					return
				}
				select {
				case <-done:
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}()

		err := Join(ctx, "Unverified", "wrongpass")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Join err = %v, want context.Canceled", err)
		}
		if got := readConf(t); got != orig {
			t.Errorf("Conf not restored after cancel mid-wait:\n%s\nwant:\n%s", got, orig)
		}
		log := readLog(t, logPath)
		if len(log) < 5 || log[len(log)-1] != "reconfigure" {
			t.Errorf("wpa_cli log = %q, want rollback reconfigure after status", log)
		}
		assertConfAtRollback(t, dir, orig)
	})

	t.Run("no previous config writes empty header on failure", func(t *testing.T) {
		dir, logPath := setup(t, "", `
case "$1" in
reconfigure)
	cp "$FAKE_WPA_CONF" "$FAKE_WPA_DIR/conf-at-reconf"
	echo OK
	;;
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tUnverified\tany\t\n'
	;;
select_network)
	echo FAIL
	;;
*)
	echo OK
	;;
esac
`)
		if err := Join(context.Background(), "Unverified", "wrongpass"); err == nil {
			t.Fatal("Join succeeded when select_network failed")
		}
		wantEmpty := conf(nil)
		if got := readConf(t); got != wantEmpty {
			t.Errorf("Conf after first-join failure:\n%s\nwant empty header-only conf:\n%s", got, wantEmpty)
		}
		if saved := Saved(); len(saved) != 0 {
			t.Errorf("Saved() after first-join failure = %v, want empty", saved)
		}
		log := readLog(t, logPath)
		if len(log) != 4 || log[3] != "reconfigure" {
			t.Errorf("wpa_cli log = %q, want rollback reconfigure", log)
		}
		assertConfAtRollback(t, dir, wantEmpty)
	})

	t.Run("timeout restores previous config", func(t *testing.T) {
		oldTimeout, oldPoll := joinTimeout, joinPoll
		joinTimeout, joinPoll = 50*time.Millisecond, 10*time.Millisecond
		t.Cleanup(func() { joinTimeout, joinPoll = oldTimeout, oldPoll })

		dir, logPath := setup(t, orig, `
case "$1" in
reconfigure)
	cp "$FAKE_WPA_CONF" "$FAKE_WPA_DIR/conf-at-reconf"
	echo OK
	;;
list_networks)
	printf 'network id / ssid / bssid / flags\n0\tUnverified\tany\t\n1\tHome\tany\t\n'
	;;
select_network)
	echo OK
	;;
status)
	echo "wpa_state=4WAY_HANDSHAKE"
	;;
*)
	echo OK
	;;
esac
`)
		err := Join(context.Background(), "Unverified", "wrongpass")
		if err == nil || !strings.Contains(err.Error(), "4way_handshake") {
			t.Fatalf("Join err = %v, want timeout error with 4way_handshake", err)
		}
		if got := readConf(t); got != orig {
			t.Errorf("Conf not restored after timeout:\n%s\nwant:\n%s", got, orig)
		}
		log := readLog(t, logPath)
		if len(log) < 5 || log[len(log)-1] != "reconfigure" {
			t.Errorf("wpa_cli log = %q, want rollback reconfigure after timeout", log)
		}
		assertConfAtRollback(t, dir, orig)
	})
}
