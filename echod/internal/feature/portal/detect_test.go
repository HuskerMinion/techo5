package portal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A network that answers with a page sending the browser on (Omada's 200 with a script), in place of a
// redirect: the host it sends to is the sign-in page's all the same.
func TestPageThatSendsOn(t *testing.T) {
	omada := `<html><head></head><body><script type="text/javascript" language="javascript">` +
		`top.location.href="https://192.0.2.2:8843/portal/abc?cid=02-00-00-00-00-01&t=1";</script></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(omada))
	}))
	defer srv.Close()
	if got := newChecker(srv.URL)(context.Background()); got.v != signIn || got.host != "192.0.2.2" {
		t.Errorf("Omada's page: %+v", got)
	}
	for body, want := range map[string]string{
		omada: "192.0.2.2",
		`<script>window.location = 'http://login.example.invalid/x';</script>`:                "login.example.invalid",
		`<script>location.replace("https://wifi.example.invalid:8443/p")</script>`:            "wifi.example.invalid",
		`<meta http-equiv="refresh" content="0; url=http://198.51.100.7/login">`:              "198.51.100.7",
		`<META HTTP-EQUIV=Refresh CONTENT="0;URL=http://portal.example.invalid/">`:            "portal.example.invalid",
		`<html><body>Welcome. <a href="http://example.invalid/terms">Terms</a></body></html>`: "",
		`<script>location.href = "/relative/page";</script>`:                                  "",
	} {
		if got := pageSendsTo([]byte(body)); got != want {
			t.Errorf("pageSendsTo(%q) = %q, want %q", body, got, want)
		}
	}
}
