package setup

import (
	"fmt"
	"html"
	"log/slog"
	"net/http"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/security"
)

func init() { saves["screenkey"] = saveScreenKey }

// screenPageSection is /screen.png's address, key and all, on the Privacy tab of a device with a
// screen: the page answers nothing else (feature/camera screenRefused). The switch is on the device's
// screen and in Home Assistant, as Screen web access, not here.
func screenPageSection(w http.ResponseWriter, token string) {
	if !security.ScreenPage() {
		return
	}
	s := config.Get().Security
	// The key is never on the card's line: the address it makes is as good as a password.
	sectionOpen(w, "screenpage", tr("web_screenpage_title"), onOff(s.Screen && s.ScreenKey != ""))
	if !s.Screen || s.ScreenKey == "" {
		fmt.Fprintf(w, `<p style="margin:0">%s</p>`, tr("web_screenpage_off"))
	} else {
		k := html.EscapeString(s.ScreenKey)
		fmt.Fprintf(w, `<p style="margin:0">%s</p>
		 <p><a id="screenlink" href="/screen.png?key=%s" style="word-break:break-all">/screen.png?key=%s</a></p>
		 <script>var s=document.getElementById('screenlink');s.textContent=location.origin+s.getAttribute('href');</script>
		 <form method="post" action="/setup/save">`, tr("web_screenpage_on"), k, k)
		hidden(w, token, "screenkey")
		fmt.Fprintf(w, `<p><button type="submit" class="danger">%s</button></p></form>`, tr("web_screenpage_new_key"))
	}
	fmt.Fprintf(w, `<p class="note">%s</p>`, tr("web_screenpage_note"))
	sectionClose(w)
}

func saveScreenKey(*http.Request) string {
	if !config.Get().Security.Screen {
		return tr("web_screenpage_access_off")
	}
	if err := security.Get().ReplaceScreenKey(); err != nil {
		return err.Error()
	}
	slog.Info("setup page: screen page key replaced")
	return ""
}
