package config

import "testing"

// Keeping the setup page to the tailnet is this device's: off by default, never in an exported file, and
// a restore never turns it on or off.
func TestSetupPageTailnetOnlyIsTheDevicesOwn(t *testing.T) {
	if Defaults().SetupPage.TailnetOnly {
		t.Fatal("on by default")
	}
	c := Defaults()
	c.SetupPage.TailnetOnly = true
	ClearSecrets(&c)
	if c.SetupPage.TailnetOnly {
		t.Error("exported")
	}
	file, here := Defaults(), Defaults()
	file.SetupPage.TailnetOnly = true
	here.SetupPage.TailnetOnly = false
	KeepOwn(&file, here)
	if file.SetupPage.TailnetOnly {
		t.Error("a restore turned it on")
	}
	here.SetupPage.TailnetOnly = true
	KeepOwn(&file, here)
	if !file.SetupPage.TailnetOnly {
		t.Error("a restore turned it off")
	}
}
