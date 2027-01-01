package setup

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
)

// The line that says how far an install is, on the Add-ons card and the Updates card. It is kept up to
// date in place. The whole page used to be loaded again every three seconds, which shut whatever was
// open on it and lost what was being typed.
func init() {
	routes["/setup/progress/addons"] = progressRoute(addonsProgress)
	routes["/setup/progress/update"] = progressRoute(updateProgress)
}

// The work a line is about. Variables, so that a test can have some without installing anything.
var (
	addonsBusy = func() (id, version, what string, at float32, on bool) {
		j, on := addons.Get().Busy()
		return j.ID, j.Version, j.What, j.At, on
	}
	updateBusy = func() (version string, at float32, on bool) {
		on, at = firmware.Get().Installing()
		return firmware.Get().Offered(), at, on
	}
)

// addonsProgress is what the add-ons are busy with, as HTML, and whether they are.
func addonsProgress() (string, bool) {
	id, version, what, at, on := addonsBusy()
	if !on {
		return "", false
	}
	key := addonsBusyWords[what]
	if key == "" {
		key = "web_addons_busy_working_on_s"
	}
	line := trf(key, `<strong>`+html.EscapeString(id)+` `+html.EscapeString(version)+`</strong>`)
	switch what {
	case "downloading":
		line += fmt.Sprintf(`: %d%%`, int(at*100))
	case "trying":
		line += `: ` + tr("web_addons_busy_trying_why")
	}
	return line + `.`, true
}

// updateProgress is how far the device's own update is, as HTML, and whether there is one.
func updateProgress() (string, bool) {
	version, at, on := updateBusy()
	if !on {
		return "", false
	}
	return trf("web_updates_installing_s_s", html.EscapeString(version), fmt.Sprintf(`%d%%`, int(at*100))), true
}

// progressRoute answers a page that asks how far the work is.
func progressRoute(of func() (string, bool)) func(*Feature, http.ResponseWriter, *http.Request) {
	return func(f *Feature, w http.ResponseWriter, r *http.Request) {
		if _, in := f.session(r); !in {
			notLetIn(w)
			return
		}
		line, busy := of()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(map[string]any{"busy": busy, "line": line})
	}
}

// progressPoll keeps the element id up to date from /setup/progress/name. When the work is over the page
// is loaded again to show what came of it, but only where nobody has used it since it was drawn: once
// something was opened or typed, the line becomes a link that does it instead.
func progressPoll(id, name string) string {
	return fmt.Sprintf(`<script>(()=>{let used=false;for(const e of ['click','input','keydown'])document.addEventListener(e,()=>{used=true},true);
	 const el=document.getElementById(%q);
	 const over=()=>{if(!used){location.reload();return}
	  const a=document.createElement('a');a.href='';a.textContent=%q;a.onclick=e=>{e.preventDefault();location.reload()};el.replaceChildren(a)};
	 const tick=async()=>{try{const r=await fetch('/setup/progress/%s',{cache:'no-store'});if(!r.ok){over();return}
	  const s=await r.json();if(!s.busy){over();return}
	  if(el.innerHTML!==s.line)el.innerHTML=s.line}catch(e){}setTimeout(tick,3000)};setTimeout(tick,3000)})()</script>`, id, tr("web_check_again"), name)
}
