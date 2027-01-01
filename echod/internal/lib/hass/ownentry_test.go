package hass

import (
	"context"
	"strings"
	"testing"
)

func TestRemoveOwnEntryDeletesOnlyItsESPHomeEntry(t *testing.T) {
	f := newFakeAdminHA(t, map[string]bool{"tok": true}, "esp1,ma1\n")
	defer f.Close()
	c := newClient(f.URL, "tok")

	n, err := c.RemoveOwnEntry(context.Background(), "aa:bb:cc:dd:ee:01")
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n != 1 || len(f.deleted) != 1 || f.deleted[0] != "esp1" {
		t.Errorf("deleted %v (%d); want only esp1, its ESPHome entry", f.deleted, n)
	}
	if !strings.Contains(f.template, "('mac', 'aa:bb:cc:dd:ee:01')") {
		t.Errorf("the template does not look for this address:\n%s", f.template)
	}
}

func TestRemoveOwnEntryTakesOnlyAnAddress(t *testing.T) {
	c := newClient("http://ha.invalid:8123", "tok")
	for _, mac := range []string{"", "aa:bb", "AA:BB:CC:DD:EE:01", "aa:bb:cc:dd:ee:01') }}{{ x"} {
		if _, err := c.RemoveOwnEntry(context.Background(), mac); err == nil {
			t.Errorf("%q was taken", mac)
		}
	}
}
