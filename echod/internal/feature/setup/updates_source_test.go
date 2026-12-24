package setup

import (
	"net/url"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/update"
)

// The update source is typed on the setup page, kept as a folder address, shown back, and said to
// replace the channel; a bad address is refused in words and changes nothing. A build with no releases of
// its own (a panel) has no such field.
func TestTheUpdateSourceIsSavedAndShown(t *testing.T) {
	f, c := in(t)
	body := get(f, "/setup?tab=system", c).Body.String()
	if !update.Published() {
		if strings.Contains(body, `name="source"`) {
			t.Error("a build with no releases of its own shows the update source")
		}
		return
	}
	if !strings.Contains(body, `name="source"`) || !strings.Contains(body, "Update from") ||
		!strings.Contains(body, "leave empty for GitHub") {
		t.Fatal("the update source field is not on the page")
	}
	if strings.Contains(body, "the update channel does not apply") {
		t.Error("the channel is said not to apply with no source set")
	}

	to := post(t, f, c, url.Values{"what": {"update-source"}, "source": {"http://127.0.0.1:1/techo5"}})
	if to.Query().Get("problem") != "" || to.Query().Get("at") != "updates" || to.Fragment != "sec-updates" {
		t.Errorf("saving the source was sent to %s", to)
	}
	if got := config.Get().Update.Source; got != "http://127.0.0.1:1/techo5/" {
		t.Errorf("kept %q", got)
	}
	body = get(f, "/setup?tab=system", c).Body.String()
	if !strings.Contains(body, `value="http://127.0.0.1:1/techo5/"`) || !strings.Contains(body, "the update channel does not apply") {
		t.Error("the saved source and the note about the channel are not on the page")
	}

	to = post(t, f, c, url.Values{"what": {"update-source"}, "source": {"http://user:pw@127.0.0.1:1/x/"}})
	if to.Query().Get("problem") == "" || config.Get().Update.Source != "http://127.0.0.1:1/techo5/" {
		t.Errorf("an address with a login was taken: %s, %q", to, config.Get().Update.Source)
	}

	to = post(t, f, c, url.Values{"what": {"update-source"}, "source": {""}})
	if to.Query().Get("problem") != "" || config.Get().Update.Source != "" {
		t.Errorf("clearing the source: %s, %q", to, config.Get().Update.Source)
	}
}
