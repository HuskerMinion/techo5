package setup

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
)

// How long an add-on may have the device listen on is offered on its card, 30 seconds at first, and only
// what is offered is saved, for an add-on that may at all.
func TestAddonListenLimit(t *testing.T) {
	was := addonListens
	t.Cleanup(func() { addonListens = was })
	addonListens = func(id string) bool { return id == "techo5-meals" }
	f, c := in(t)
	card := func(id string) string {
		w := httptest.NewRecorder()
		addonListen(w, "tok", addons.Status{ID: id})
		return w.Body.String()
	}
	if got := card("techo5-other"); got != "" {
		t.Errorf("drawn for an add-on without listen.longer: %s", got)
	}
	if got := card("techo5-meals"); strings.Count(got, "<option") != 5 || !strings.Contains(got, `value="30" selected`) {
		t.Errorf("at first: %s", got)
	}
	save := func(id, seconds string) string {
		return post(t, f, c, url.Values{"what": {"addon-listen"}, "id": {id}, "seconds": {seconds}}).Query().Get("problem")
	}
	if p := save("techo5-meals", "90"); p != "" {
		t.Fatalf("saving: %s", p)
	}
	if got := card("techo5-meals"); config.Get().Home.AddonListen["techo5-meals"] != 90 || !strings.Contains(got, `value="90" selected`) {
		t.Errorf("saved %v: %s", config.Get().Home.AddonListen, got)
	}
	for _, x := range [][2]string{{"techo5-meals", "91"}, {"techo5-meals", ""}, {"techo5-other", "60"}} {
		if save(x[0], x[1]) == "" {
			t.Errorf("saved %v", x)
		}
	}
	if got := config.Get().Home.AddonListen; len(got) != 1 || got["techo5-meals"] != 90 {
		t.Errorf("after refusals: %v", got)
	}
}
