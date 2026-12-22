//go:build linux

package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The migration update (INSTALLER-618 10.7) against a fake store: slot a is the 4.9 tree, slot b runs 6.18.

type migRig struct {
	*imgRig
	avail, s49old, wayBack, userdata, used int64
	statErr, usageErr                      error
	removed                                []string
}

// newMigRig: a Dot 4 running 6.18 from b, slot a the 4.9 tree and the way-back set on userdata. The
// figures are the 12.3 example with a small new image: A is the free space, the 4.9 release is 44 MB with a
// 50 MB tree bound.
func newMigRig(t *testing.T, avail float64) *migRig {
	t.Helper()
	r := &migRig{imgRig: newImgRig(t, "b", map[string]string{"b": "good", "a": "good"}, 70*1024)}
	r.avail, r.s49old, r.wayBack = mbf(avail), 80*mbyte, mbf(22.4) // logical; counted at half
	r.userdata, r.used = 180*mbyte, 100*mbyte
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(r.store, "slots", "a", "usr"), 0o755))
	must(os.WriteFile(filepath.Join(r.store, "slots", "a", "usr", "tree"), []byte("4.9"), 0o644))
	must(os.MkdirAll(filepath.Join(r.store, wayBackDir), 0o755))
	must(os.WriteFile(filepath.Join(r.store, wayBackDir, "boot_b.img"), []byte("w"), 0o644))
	set(t, &freeAt, func(string) int64 { return r.avail })
	set(t, &userdataFigures, func(string) (int64, int64, error) { return r.userdata, r.used, r.statErr })
	set(t, &diskUsage, func(p string) (int64, error) {
		if r.usageErr != nil {
			return 0, r.usageErr
		}
		switch filepath.Base(p) {
		case "a":
			if !present(p) {
				return 0, nil
			}
			return r.s49old, nil
		case wayBackDir:
			if !present(p) {
				return 0, nil
			}
			return r.wayBack, nil
		}
		return 0, nil
	})
	set(t, &u31Passed, false)
	t.Cleanup(func() { setMigrationCard(nil, "", ""); takeGrant() })
	setMigrationCard(nil, "", "")
	takeGrant()
	return r
}

func (r *migRig) manifest() Manifest {
	m := r.imgRig.manifest()
	m.Rootfs[rootfsKey49] = Binary{URL: "x", SHA256: strings.Repeat("0", 64), Size: 44 * mbyte, TreeFlashBytes: 50 * mbyte}
	return m
}

func (r *migRig) install() error {
	return installImage(context.Background(), r.manifest(), nil, nil)
}

func (r *migRig) modeFile() string {
	b, _ := os.ReadFile(filepath.Join(r.store, "return-49-mode"))
	return string(b)
}

// snapshot is every path of the store with a hash of its content, to prove a refusal wrote nothing.
func (r *migRig) snapshot() string {
	var out []string
	filepath.WalkDir(r.store, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(r.store, p)
		if rel == ".update.lock" {
			return nil
		}
		if err != nil || d.IsDir() {
			out = append(out, rel+"/")
			return nil
		}
		b, _ := os.ReadFile(p)
		h := sha256.Sum256(b)
		out = append(out, rel+" "+hex.EncodeToString(h[:4]))
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func (r *migRig) grant(t *testing.T) *ConsentNeededError {
	t.Helper()
	err := r.install()
	var need *ConsentNeededError
	if !errors.As(err, &need) {
		t.Fatalf("no consent card: %v", err)
	}
	o, ok := CurrentMigrationOffer()
	if !ok || o.ID != need.Offer.ID {
		t.Fatalf("the offer is not on the card: %+v %v", o, ok)
	}
	if err := GrantMigrationConsent(o.Mode, o.ID); err != nil {
		t.Fatal(err)
	}
	return need
}

func TestUnmeasurableRefusesAndWritesNothing(t *testing.T) {
	cases := map[string]func(r *migRig, m *Manifest){
		"no 4.9 manifest": func(r *migRig, m *Manifest) { delete(m.Rootfs, rootfsKey49) },
		"4.9 size missing": func(r *migRig, m *Manifest) {
			b := m.Rootfs[rootfsKey49]
			b.TreeFlashBytes = 0
			m.Rootfs[rootfsKey49] = b
		},
		"df unreadable":       func(r *migRig, m *Manifest) { freeAt = func(string) int64 { return -1 } },
		"userdata unreadable": func(r *migRig, m *Manifest) { r.statErr = errors.New("boom") },
		"tree unreadable":     func(r *migRig, m *Manifest) { r.usageErr = errors.New("EIO") },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			r := newMigRig(t, 57.6)
			m := r.manifest()
			mut(r, &m)
			before := r.snapshot()
			err := installImage(context.Background(), m, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "4.9 system in slot a") {
				t.Fatalf("got %v", err)
			}
			if _, ok := CurrentMigrationOffer(); ok {
				t.Error("a consent was offered without numbers")
			}
			if r.snapshot() != before || r.ran("txn-begin") {
				t.Errorf("something was written; calls %v", r.calls())
			}
		})
	}
}

func TestShortfallOffersTheUSBCardAndNoConsentWritesNothing(t *testing.T) {
	r := newMigRig(t, 57.6) // 12.3: needs 73.4, has 57.6; U31 is open
	before := r.snapshot()
	err := r.install()
	var need *ConsentNeededError
	if !errors.As(err, &need) || need.Changed || need.Offer.Mode != ModeUSBOnly {
		t.Fatalf("got %v", err)
	}
	o, ok := CurrentMigrationOffer()
	if !ok || o.Button != ButtonUSBOnly || !strings.Contains(o.Text, "full reinstall over USB") || o.Report == "" {
		t.Fatalf("offer %+v", o)
	}
	if r.snapshot() != before || r.ran("txn-begin") {
		t.Error("an unconsented update wrote something")
	}
	if text, report := MigrationNotice(); text != o.Text || !strings.Contains(report, "free 57.6 MB") {
		t.Errorf("notice %q report %q", text, report)
	}
	// a consent for an offer that is not on the card is refused
	if err := GrantMigrationConsent(ModeInstallerOnly, o.ID); !errors.Is(err, ErrNoOffer) {
		t.Errorf("wrong mode: %v", err)
	}
	if err := GrantMigrationConsent(ModeUSBOnly, "nope"); !errors.Is(err, ErrNoOffer) {
		t.Errorf("wrong id: %v", err)
	}
	if err := r.install(); !errors.As(err, &need) {
		t.Errorf("a refused consent let the update through: %v", err)
	}
}

func TestConsentRecordsTheModeBeforeAnyRemoval(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	// slotctl refuses txn-begin: the record is on flash, nothing was removed (a cut after the record)
	r.fail("txn-begin", 2)
	if err := r.install(); err == nil {
		t.Fatal("txn-begin refused but the update went on")
	}
	if got := ParseReturnMode(r.modeFile()); got != ModeUSBOnly {
		t.Fatalf("mode file %q", r.modeFile())
	}
	for _, p := range []string{filepath.Join("slots", "a", "usr", "tree"), filepath.Join(wayBackDir, "boot_b.img")} {
		if !present(filepath.Join(r.store, p)) {
			t.Errorf("%s was removed before slot a was installing", p)
		}
	}
	if _, err := os.Stat(filepath.Join(r.store, "return-49-mode.new")); err == nil {
		t.Error("the aside file was left")
	}
	rec := r.modeFile()
	for _, want := range []string{"txn=", "avail=57600000", "s49_old=40000000", "card=1", "time="} {
		if !strings.Contains(rec, want) {
			t.Errorf("record lacks %s: %q", want, rec)
		}
	}
}

func TestConsentedUpdateRemovesWayBackAndTreeThenInstallsTheImage(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	if present(filepath.Join(r.store, "slots", "a")) || present(filepath.Join(r.store, wayBackDir)) {
		t.Error("the tree or the way-back set is still there")
	}
	if b, _ := os.ReadFile(filepath.Join(r.store, "slots", "a.img")); string(b) != string(r.body) {
		t.Error("slots/a.img is not the image")
	}
	if ParseReturnMode(r.modeFile()) != ModeUSBOnly {
		t.Error("the mode is gone")
	}
	calls := r.calls()
	if !strings.HasPrefix(calls[len(calls)-1], "resume") {
		t.Errorf("calls %v", calls)
	}
	// the transaction id in the record is the one slotctl was given
	id := ""
	for _, c := range calls {
		if strings.HasPrefix(c, "txn-begin") {
			id = strings.Fields(c)[4]
		}
	}
	if !strings.Contains(r.modeFile(), "txn="+id+"\n") {
		t.Errorf("record %q does not name transaction %s", r.modeFile(), id)
	}
	if _, ok := CurrentMigrationOffer(); ok {
		t.Error("the offer outlived the consent")
	}
}

func TestACutDuringTheRemovalIsFinishedByTheRetry(t *testing.T) {
	for _, victim := range []string{wayBackDir, "a"} {
		t.Run(victim, func(t *testing.T) {
			r := newMigRig(t, 57.6)
			r.grant(t)
			real := removeTree
			set(t, &removeTree, func(p string) error {
				if filepath.Base(p) == victim {
					return errors.New("cut")
				}
				return real(p)
			})
			if err := r.install(); err == nil || !strings.Contains(err.Error(), "removing") {
				t.Fatalf("got %v", err)
			}
			if ParseReturnMode(r.modeFile()) != ModeUSBOnly {
				t.Fatal("the record is missing after the cut")
			}
			// slotctl made slot a installing for this transaction before the removal
			os.WriteFile(filepath.Join(r.store, "slots", "a.state"), []byte("installing\n"), 0o644)
			os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
			os.WriteFile(filepath.Join(r.store, "update-618", "txn"), []byte("id=x\nslot=a\n"), 0o644)
			removeTree = real
			before := r.modeFile()
			// the retry asks for no consent again and finishes
			if err := r.install(); err != nil {
				t.Fatal(err)
			}
			if r.modeFile() != before {
				t.Error("the mode record changed")
			}
			if present(filepath.Join(r.store, "slots", "a")) || present(filepath.Join(r.store, wayBackDir)) {
				t.Error("the retry left something")
			}
		})
	}
}

func TestNoDowngradeOrUpgradeOnceTheRemovalBegan(t *testing.T) {
	for name, avail := range map[string]float64{"worse": 20, "better": 200} {
		t.Run(name, func(t *testing.T) {
			r := newMigRig(t, 57.6)
			r.grant(t)
			r.fail("txn-begin", 2)
			r.install() // recorded, then cut
			os.Remove(filepath.Join(r.dir, "rc-txn-begin"))
			os.WriteFile(filepath.Join(r.store, "slots", "a.state"), []byte("installing\n"), 0o644)
			os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
			os.WriteFile(filepath.Join(r.store, "update-618", "txn"), []byte("id=x\nslot=a\n"), 0o644)
			before := r.modeFile()
			r.avail = mbf(avail)
			err := r.install()
			var need *ConsentNeededError
			if errors.As(err, &need) {
				t.Fatalf("consent asked again: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.modeFile() != before {
				t.Errorf("the mode file changed: %q", r.modeFile())
			}
		})
	}
}

func TestAConsentOnlyCoversTheModeItWasShown(t *testing.T) {
	// consent for installer-only (U31 passed), then the measurement under the lock gives usb-only
	r := newMigRig(t, 60)
	u31Passed = true
	r.grant(t)
	if o, _ := CurrentMigrationOffer(); o.Mode != ModeInstallerOnly {
		t.Fatalf("setup: %+v", o)
	}
	r.avail = mbf(15) // 15 + 40 + 22.4 = 77.4 < 82.1: no longer provable
	before := r.snapshot()
	err := r.install()
	var need *ConsentNeededError
	if !errors.As(err, &need) || !need.Changed || need.Offer.Mode != ModeUSBOnly {
		t.Fatalf("got %v", err)
	}
	if r.snapshot() != before || r.ran("txn-begin") {
		t.Error("a mismatched consent wrote something")
	}
	if o, ok := CurrentMigrationOffer(); !ok || o.Mode != ModeUSBOnly {
		t.Errorf("the new card is not shown: %+v", o)
	}

	// and the reverse: consent for usb-only, then it becomes provable (installer-only)
	r2 := newMigRig(t, 15)
	r2.grant(t)
	u31Passed = true
	r2.avail = mbf(60)
	before = r2.snapshot()
	if err := r2.install(); !errors.As(err, &need) || !need.Changed || need.Offer.Mode != ModeInstallerOnly {
		t.Fatalf("reverse: %v", err)
	}
	if r2.snapshot() != before {
		t.Error("the reverse mismatch wrote something")
	}

	// the same mode but a materially different measurement is a different card too
	r3 := newMigRig(t, 57.6)
	r3.grant(t)
	r3.avail = mbf(30)
	if err := r3.install(); !errors.As(err, &need) || !need.Changed {
		t.Errorf("a shortfall of other size: %v", err)
	}
}

func TestAConsentThatIsNoLongerNeededIsSpentAndD1Goes(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	r.avail = mbf(90) // the wireless check passes now
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	if r.modeFile() != "" {
		t.Error("a unit whose check passes got the mode file")
	}
	if !present(filepath.Join(r.store, wayBackDir)) {
		t.Error("W was dropped on a D1 unit")
	}
	if present(filepath.Join(r.store, "slots", "a")) {
		t.Error("the 4.9 tree stayed")
	}
	if text, _ := MigrationNotice(); text != TextD1 {
		t.Errorf("card %q", text)
	}
	if _, _, ok := takeGrant(); ok {
		t.Error("the consent was kept")
	}
}

func TestAStaleModeFileGoesWithD1BeforeTheTransaction(t *testing.T) {
	r := newMigRig(t, 90)
	os.WriteFile(filepath.Join(r.store, "return-49-mode"), []byte("mode=usb-only\n"), 0o644)
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	if r.modeFile() != "" {
		t.Error("the stale mode file stayed on a unit whose check passes")
	}
}

func TestARecordedModeStandsForARetryAndOtherModesNeedConsent(t *testing.T) {
	r := newMigRig(t, 57.6)
	os.WriteFile(filepath.Join(r.store, "return-49-mode"), []byte("mode=usb-only\n"), 0o644)
	if err := r.install(); err != nil {
		t.Fatalf("the recorded mode did not stand: %v", err)
	}
	// another mode on file: no write, the new card
	r2 := newMigRig(t, 57.6)
	os.WriteFile(filepath.Join(r2.store, "return-49-mode"), []byte("mode=installer-only\n"), 0o644)
	before := r2.snapshot()
	var need *ConsentNeededError
	if err := r2.install(); !errors.As(err, &need) || need.Offer.Mode != ModeUSBOnly || r2.snapshot() != before {
		t.Errorf("got %v", err)
	}
}

func TestAModeFileNobodyUnderstandsRefuses(t *testing.T) {
	r := newMigRig(t, 90)
	os.WriteFile(filepath.Join(r.store, "return-49-mode"), []byte("sideways\n"), 0o644)
	before := r.snapshot()
	if err := r.install(); err == nil || r.snapshot() != before || r.ran("txn-begin") {
		t.Errorf("got %v", err)
	}
}

func TestAnImageThatCannotFitAfterTheRemovalRefusesBeforeAnyWrite(t *testing.T) {
	r := newMigRig(t, 0.001)
	r.s49old, r.wayBack = 2000, 0 // removal frees almost nothing
	before := r.snapshot()
	r.grant2(t)
	if err := r.install(); err == nil || !strings.Contains(err.Error(), "short") {
		t.Fatalf("got %v", err)
	}
	if r.snapshot() != before || r.ran("txn-begin") {
		t.Error("something was written")
	}
}

// grant2 grants the shown card without asserting it was the only outcome.
func (r *migRig) grant2(t *testing.T) {
	t.Helper()
	r.install()
	if o, ok := CurrentMigrationOffer(); ok {
		GrantMigrationConsent(o.Mode, o.ID)
	}
}

func TestADifferentSlotNeverRunsTheMigration(t *testing.T) {
	// running a (6.18 image slot), target b: no measurement, no record, no removal
	r := newMigRig(t, 57.6)
	os.Remove(filepath.Join(r.store, "slots", "a.state"))
	os.WriteFile(filepath.Join(r.store, "slots", "a.state"), []byte("good\n"), 0o644)
	os.WriteFile(filepath.Join(r.store, "slots", "a.meta"), []byte("release=1\nimage_sha256="+strings.Repeat("a", 64)+"\n"), 0o644)
	os.WriteFile(filepath.Join(r.store, "active"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(r.dir, "slot"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(r.store, "slots", "b.state"), []byte("bad\n"), 0o644)
	// b is written through the volume, which this rig has none of: whatever happens, no migration state appears
	r.install()
	if _, ok := CurrentMigrationOffer(); ok || r.modeFile() != "" {
		t.Error("the migration ran for target b")
	}
}

// realSlotctl is techo5-dot's slotctl, named by TECHO5_SLOTCTL; the test that runs it is skipped without it.
var realSlotctl = os.Getenv("TECHO5_SLOTCTL")

// The real slotctl (run through sh on a temp store): txn-begin, the way-back set removed, a cut, then a
// slotctl cancel (which retires the transaction but leaves slot a installing), then the retry. The mode must
// stay and the wireless check must not take D1 although W is gone.
func TestACancelAfterTheRemovalBeganKeepsTheMode(t *testing.T) {
	if realSlotctl == "" {
		t.Skip("TECHO5_SLOTCTL (techo5-dot's slotctl) is not set")
	}
	r := newMigRig(t, 57.6)
	wrap := filepath.Join(r.dir, "real-slotctl")
	os.WriteFile(wrap, []byte("#!/bin/sh\nSLOT_FILE="+filepath.Join(r.dir, "slot")+" exec sh "+realSlotctl+" \"$@\"\n"), 0o755)
	set(t, &slotctl, wrap)
	r.grant(t)
	real := removeTree
	set(t, &removeTree, func(p string) error {
		if filepath.Base(p) == "a" {
			return errors.New("cut")
		}
		return real(p)
	})
	if err := r.install(); err == nil || !strings.Contains(err.Error(), "removing the 4.9 system") {
		t.Fatalf("got %v", err)
	}
	if present(filepath.Join(r.store, wayBackDir)) {
		t.Fatal("W was not removed before the cut")
	}
	if got := slotStateOf("a"); got != "installing" {
		t.Fatalf("slot a is %q after txn-begin", got)
	}
	if out, err := slotctlRun(context.Background(), nil, "cancel"); err != nil {
		t.Fatalf("cancel: %v %s", err, out)
	}
	if txnField("slot") != "" || slotStateOf("a") != "installing" {
		t.Fatalf("after cancel: txn %q state %q", txnField("slot"), slotStateOf("a"))
	}
	removeTree = real
	before := r.modeFile()
	r.avail = mbf(200) // the wireless check would pass now
	plan, err := planMigration618(r.manifest(), r.bin)
	if err != nil {
		t.Fatal(err)
	}
	if r.modeFile() != before || !plan.dropW {
		t.Errorf("the mode was changed or D1 taken: %q %+v", r.modeFile(), plan)
	}
	if text, _ := MigrationNotice(); text == TextD1 {
		t.Error("D1 shown")
	}
}

func TestAWayBackSetGoneWithAModeIsARemovalThatBegan(t *testing.T) {
	r := newMigRig(t, 90)
	os.WriteFile(filepath.Join(r.store, "return-49-mode"), []byte("mode=usb-only\n"), 0o644)
	os.RemoveAll(filepath.Join(r.store, wayBackDir))
	plan, err := planMigration618(r.manifest(), r.bin)
	if err != nil || r.modeFile() == "" || !plan.dropW {
		t.Errorf("%v %q %+v", err, r.modeFile(), plan)
	}
}

func TestNoConsentIsRecordedForAnUpdateThatRefusesOnAttempts(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	os.MkdirAll(filepath.Join(r.store, "update-618"), 0o755)
	os.WriteFile(filepath.Join(r.store, "update-618", "attempts-a"), []byte(r.bin.SHA256+" 3\n"), 0o644)
	if err := r.install(); err == nil || !strings.Contains(err.Error(), "attempts") {
		t.Fatalf("got %v", err)
	}
	if r.modeFile() != "" {
		t.Error("a consent was recorded for a refused update")
	}
}

func TestAGrantDoesNotSurviveAChangedCard(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	r.avail = mbf(30) // another shortfall: the card changes, the old grant must be gone
	var need *ConsentNeededError
	if err := r.install(); !errors.As(err, &need) {
		t.Fatal(err)
	}
	if _, _, ok := takeGrant(); ok {
		t.Error("the grant outlived its card")
	}
}

func TestAGrantDoesNotSurviveAnUnreadableMeasurement(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	real := freeAt
	freeAt = func(string) int64 { return -1 }
	if err := r.install(); err == nil || !strings.Contains(err.Error(), "4.9 system in slot a") {
		t.Fatalf("got %v", err)
	}
	freeAt = real
	var need *ConsentNeededError
	if err := r.install(); !errors.As(err, &need) || need.Changed {
		t.Fatalf("the old grant was used: %v", err)
	}
	if r.ran("txn-begin") || r.modeFile() != "" {
		t.Error("something was written without a fresh consent")
	}
}

// The credit was an estimate: if the real space after the removal is not enough, nothing is written.
func TestTheImageIsAdmittedAgainAfterTheRemovalWithNoCredit(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	n := 0
	set(t, &freeAt, func(string) int64 {
		n++
		if present(filepath.Join(r.store, "slots", "a")) {
			return r.avail
		}
		return 1 << 20 // the tree is gone and the unit is nearly full
	})
	err := r.install()
	if err == nil || !strings.Contains(err.Error(), "short") {
		t.Fatalf("got %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(r.store, "slots", "a.img*")); len(m) != 0 || len(r.ranges) != 0 {
		t.Errorf("image bytes were written or asked for: %v %v", m, r.ranges)
	}
}

// A cut after the consent is durable and before txn-begin: the retry uses the transaction id the record names.
func TestRetryAfterACutBeforeTxnBeginKeepsTheRecordedId(t *testing.T) {
	r := newMigRig(t, 57.6)
	r.grant(t)
	r.fail("txn-begin", 2)
	if err := r.install(); err == nil {
		t.Fatal("txn-begin refused but the update went on")
	}
	// make the recorded id differ from anything a fresh id could be
	rec := strings.Replace(r.modeFile(), "txn=", "txn=old-", 1)
	rec = strings.Replace(rec, "txn=old-", "txn=old-", 1)
	os.WriteFile(filepath.Join(r.store, "return-49-mode"), []byte(rec), 0o644)
	want := ""
	for _, l := range strings.Split(rec, "\n") {
		if v, ok := strings.CutPrefix(l, "txn="); ok {
			want = v
		}
	}
	os.Remove(filepath.Join(r.dir, "rc-txn-begin"))
	if err := r.install(); err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, c := range r.calls() {
		if strings.HasPrefix(c, "txn-begin") {
			got = strings.Fields(c)[4]
		}
	}
	if got != want || !strings.Contains(r.modeFile(), "txn="+want+"\n") {
		t.Errorf("txn-begin got %q, record names %q", got, want)
	}
}

// Files added to slot a raise its logical size, not the credit, and nor does a larger new release.
func TestMigrationTreeCreditIsCapped(t *testing.T) {
	r := newMigRig(t, 60)
	for _, c := range []struct{ logical, want int64 }{
		{70 * mbyte, 35 * mbyte},
		{96_000_000, 48_000_000},
		{96_000_002, 48_000_000},
		{300 * mbyte, 48_000_000},
	} {
		r.s49old = c.logical
		for _, bound := range []int64{50 * mbyte, 90_000_000} {
			m := r.manifest()
			old := m.Rootfs[rootfsKey49]
			old.TreeFlashBytes = bound
			m.Rootfs[rootfsKey49] = old
			f, err := measureMigration(m, Binary{Size: mbyte})
			if err != nil {
				t.Fatal(err)
			}
			if f.S49Old != c.want {
				t.Errorf("logical %d, new bound %d: credit %d, want %d", c.logical, bound, f.S49Old, c.want)
			}
		}
	}
}

// The way-back set is compressed already: it counts in full, not halved and not capped.
func TestMigrationWayBackSetCountsInFull(t *testing.T) {
	r := newMigRig(t, 60)
	r.wayBack = 60 * mbyte
	f, err := measureMigration(r.manifest(), Binary{Size: mbyte})
	if err != nil {
		t.Fatal(err)
	}
	if f.WayBack != 60*mbyte {
		t.Errorf("way-back set %d, want %d", f.WayBack, 60*mbyte)
	}
}

// The same cap once the removal began, where no figures are measured again.
func TestMigrationTreeCreditIsCappedAfterTheRemovalBegan(t *testing.T) {
	r := newMigRig(t, 60)
	r.s49old = 300 * mbyte
	if err := os.WriteFile(filepath.Join(r.store, "slots", "a.state"), []byte("installing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := planMigration618(r.manifest(), Binary{Size: mbyte})
	if err != nil {
		t.Fatal(err)
	}
	if plan.credit != creditCap {
		t.Errorf("credit %d, want %d", plan.credit, creditCap)
	}
}
