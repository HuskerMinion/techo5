package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The vectors of INSTALLER-618 10.7 and 12.3 (megabytes, decimal).
func mbf(x float64) int64 { return int64(x * float64(mbyte)) }

func consentVector() SpaceFigures {
	return SpaceFigures{Userdata: 180 * mbyte, Used: 132 * mbyte, Avail: mbf(47.6), S49Old: 30 * mbyte, WayBack: mbf(22.4),
		T49: 44 * mbyte, S49NewBound: 95 * mbyte, Image: mbf(30.9)}
}

func TestMarginIsEightMiBRetryAndG(t *testing.T) {
	f := consentVector()
	if got, want := f.margin(), int64(8<<20)+1*mbyte+10*mbyte; got != want || got < mbf(19.38) || got > mbf(19.40) {
		t.Fatalf("M = %d", got)
	}
}

func TestTheConsentVectorIsUSBOnly(t *testing.T) {
	f := consentVector()
	// 100 against 127.1 (A + s49_old + W against F + max(I, new) + M)
	if h, n := f.installerHave(), f.installerNeed(); h != mbf(100) || n < mbf(127.0) || n > mbf(127.2) {
		t.Fatalf("have %d need %d", h, n)
	}
	// the streamed return needs O + F + new + M = 80 + 12.7 + 95 + 19.4 = 207.1 of 180
	if got := 80*mbyte + stagedFITMax + f.S49NewBound + f.margin(); got < mbf(207.0) || got > mbf(207.2) {
		t.Fatalf("streamed return needs %d", got)
	}
	for _, u31 := range []bool{false, true} {
		if b := ClassifyMigration(f, u31); b != BranchUSBOnly {
			t.Errorf("u31=%v: branch %v, want usb-only", u31, b)
		}
	}
}

func TestWhileU31IsOpenBranchTwoIsNeverTaken(t *testing.T) {
	f := consentVector()
	f.Avail = mbf(60) // 60 + 30 + 22.4 = 112.4 against a smaller need once the new tree is small
	f.S49NewBound = 50 * mbyte
	if !(f.installerHave() >= f.installerNeed()) || f.WirelessOK() {
		t.Fatalf("setup: have %d need %d wireless %v", f.installerHave(), f.installerNeed(), f.WirelessOK())
	}
	if b := ClassifyMigration(f, false); b != BranchUSBOnly {
		t.Errorf("U31 open: branch %v", b)
	}
	if b := ClassifyMigration(f, true); b != BranchInstallerOnly {
		t.Errorf("U31 passed: branch %v", b)
	}
}

func TestTheWirelessCheckAndItsVectors(t *testing.T) {
	// 12.3: O=60, W=22.4, s49_old=40, A=57.6, T49=44, s49_new=50, I=30.9: needs 73.4, fails
	f := SpaceFigures{Userdata: 180 * mbyte, Used: 100 * mbyte, Avail: mbf(57.6), S49Old: 40 * mbyte, WayBack: mbf(22.4), T49: 44 * mbyte,
		S49NewBound: 50 * mbyte, Image: mbf(30.9)}
	if n := f.wirelessNeed(); n < mbf(73.3) || n > mbf(73.5) || f.WirelessOK() {
		t.Errorf("need %d ok %v", f.wirelessNeed(), f.WirelessOK())
	}
	// a smaller new tree (30): max(I, 30) = 30.9, need 54.3 and A = 57.6 passes
	f.S49NewBound = 30 * mbyte
	if n := f.wirelessNeed(); n < mbf(54.2) || n > mbf(54.4) || !f.WirelessOK() {
		t.Errorf("need %d ok %v", f.wirelessNeed(), f.WirelessOK())
	}
	if b := ClassifyMigration(f, false); b != BranchWireless {
		t.Errorf("branch %v", b)
	}
	// the budget is exact at the boundary
	f.Avail = f.wirelessNeed()
	if !f.WirelessOK() {
		t.Error("exactly enough was refused")
	}
	f.Avail--
	if f.WirelessOK() {
		t.Error("one byte short passed")
	}
}

func TestAnUnknownFigureIsUnmeasurable(t *testing.T) {
	for name, mut := range map[string]func(*SpaceFigures){
		"avail": func(f *SpaceFigures) { f.Avail = -1 }, "s49old": func(f *SpaceFigures) { f.S49Old = -1 },
		"t49": func(f *SpaceFigures) { f.T49 = 0 }, "bound": func(f *SpaceFigures) { f.S49NewBound = 0 },
		"image": func(f *SpaceFigures) { f.Image = 0 }, "userdata": func(f *SpaceFigures) { f.Userdata = -1 },
	} {
		f := consentVector()
		mut(&f)
		if b := ClassifyMigration(f, true); b != BranchUnmeasurable {
			t.Errorf("%s: branch %v", name, b)
		}
	}
}

func TestTheCardsCarryTheDesignsWords(t *testing.T) {
	f := consentVector()
	o := offerFor(BranchUSBOnly, f)
	if o.Mode != ModeUSBOnly || o.Button != "Update; going back needs a USB reinstall" ||
		!strings.Contains(o.Text, "This Dot 4 does not have room for any way back to 4.9 after this update. Going back would need a full reinstall over USB from a computer.") {
		t.Errorf("card 2: %+v", o)
	}
	o1 := offerFor(BranchInstallerOnly, f)
	if o1.Mode != ModeInstallerOnly || o1.Button != "Update and use the installer to go back" ||
		!strings.Contains(o1.Text, "going back to 4.9 will only be possible with the TECHO5 installer on your computer, using USB") {
		t.Errorf("card 1: %+v", o1)
	}
	if o.ID == o1.ID {
		t.Error("two modes share an id")
	}
	if TextD1 != "This update removes the 4.9 system from this unit. To go back to 4.9 later, the 4.9 files are downloaded again." {
		t.Error("D1 text")
	}
	for _, s := range []string{o.Report, o1.Text, o.Text} {
		for _, bad := range []string{"serial", "MAC", "192.168"} {
			if strings.Contains(s, bad) {
				t.Errorf("%q in %q", bad, s)
			}
		}
	}
	if !strings.Contains(o.Report, "userdata 180.0 MB, free 47.6 MB, used 132.0 MB, of which the 4.9 system is counted at about 30.0 MB (an estimate, kept low for safety)") {
		t.Errorf("report %q", o.Report)
	}
}

// The ramdisk's parser (init-brownie rp_mode_refuses): `mode=X` on any line, else the first word of line 1.
func TestTheRecordParsesWithTheRamdisksRules(t *testing.T) {
	for _, mode := range []string{ModeInstallerOnly, ModeUSBOnly} {
		rec := string(returnModeRecord(mode, "1-2", consentVector(), 1, 1700000000))
		if got := ParseReturnMode(rec); got != mode || !Recognized(got) {
			t.Errorf("%s: parsed %q", mode, got)
		}
		if n := strings.Count(rec, "\nmode=") + strings.Count("\n"+rec[:1], "mode="); n != 0 {
			t.Errorf("another line starts with mode=: %q", rec)
		}
		if shellParse(t, rec) != mode {
			t.Errorf("the ramdisk's sed reads %q, not %s", shellParse(t, rec), mode)
		}
	}
	for text, want := range map[string]string{
		"usb-only\n":                "usb-only",
		"usb-only extra words\n":    "usb-only",
		"x\nmode=installer-only\n":  "installer-only",
		"mode=usb-only trailing\n":  "usb-only",
		"mode=\nusb-only\n":         "mode=",
		"mode=\n":                   "mode=",
		"something odd\n":           "something",
		"":                          "",
		"wireless\nmode=usb-only\n": "usb-only",
	} {
		got := ParseReturnMode(text)
		if got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
		if s := shellParse(t, text); s != got {
			t.Errorf("%q: Go %q, ramdisk sed %q", text, got, s)
		}
	}
	if Recognized("") || Recognized("wireless") || Recognized("mode=") {
		t.Error("an unrecognized mode is accepted")
	}
}

// initScript is the ramdisk init that reads the file (this repository's, or INIT_BROWNIE).
func initScript() string {
	if p := os.Getenv("INIT_BROWNIE"); p != "" {
		return p
	}
	return "../../../tools/linux/mt8512/kernel/initramfs/init-brownie"
}

// ramdiskSed is the ramdisk's busybox sed when TECHO5_BUSYBOX names it, else the host's.
func ramdiskSed(t *testing.T) string {
	if p := os.Getenv("TECHO5_BUSYBOX"); p != "" && fileExists(p) {
		return p
	}
	sed, err := exec.LookPath("sed")
	if err != nil {
		t.Skip("no sed")
	}
	return sed
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// initSedScripts are the two sed programs of rp_mode_refuses, taken from init-brownie itself.
func initSedScripts(t *testing.T) (first, second string) {
	b, err := os.ReadFile(initScript())
	if err != nil {
		t.Skip("init-brownie is not here")
	}
	re1 := regexp.MustCompile(`\$BB sed -n '(s/\^mode=[^']*)' \$S/return-49-mode`)
	re2 := regexp.MustCompile(`\$BB sed -n '(1\{[^']*)' \$S/return-49-mode`)
	m1, m2 := re1.FindSubmatch(b), re2.FindSubmatch(b)
	if m1 == nil || m2 == nil {
		t.Fatal("the sed lines of rp_mode_refuses were not found in init-brownie")
	}
	return string(m1[1]), string(m2[1])
}

// shellParse runs the very two sed commands of the ramdisk's rp_mode_refuses.
func shellParse(t *testing.T, text string) string {
	t.Helper()
	sed := ramdiskSed(t)
	s1, s2 := initSedScripts(t)
	sub := []string{}
	if filepath.Base(sed) == "busybox" {
		sub = []string{"sed"}
	}
	run := func(script string) string {
		c := exec.Command(sed, append(sub, "-n", script)...)
		c.Stdin = strings.NewReader(text)
		out, _ := c.Output()
		return strings.TrimRight(strings.SplitN(string(out), "\n", 2)[0], "\n")
	}
	m := run(s1)
	if m == "" {
		m = run(s2)
	}
	return m
}
